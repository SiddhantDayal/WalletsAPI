package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func setupTransferTest(t *testing.T) (*app, *sql.DB, string, string) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL integration tests")
	}

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("connect to test database: %v", err)
	}
	if err := migrate(ctx, db); err != nil {
		t.Fatalf("prepare test database: %v", err)
	}

	fromID, err := randomID()
	if err != nil {
		t.Fatalf("generate sender ID: %v", err)
	}
	toID, err := randomID()
	if err != nil {
		t.Fatalf("generate recipient ID: %v", err)
	}
	for _, row := range []struct {
		id      string
		balance int64
	}{{fromID, 500}, {toID, 100}} {
		_, err := db.ExecContext(ctx, `INSERT INTO accounts(id, username, password_hash, password_salt, balance_paise)
			VALUES($1,$2,'test-hash','test-salt',$3)`, row.id, "test-"+row.id, row.balance)
		if err != nil {
			t.Fatalf("insert test account: %v", err)
		}
	}
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM transfers WHERE from_account_id IN ($1,$2) OR to_account_id IN ($1,$2)`, fromID, toID)
		_, _ = db.Exec(`DELETE FROM accounts WHERE id IN ($1,$2)`, fromID, toID)
	})
	return &app{db: db}, db, fromID, toID
}

func runTransferRequest(t *testing.T, a *app, fromID, toID string, amount int64) *httptest.ResponseRecorder {
	t.Helper()
	key, err := randomID()
	if err != nil {
		t.Fatalf("generate idempotency key: %v", err)
	}
	return runTransferRequestWithKey(t, a, fromID, toID, amount, key)
}

func runTransferRequestWithKey(t *testing.T, a *app, fromID, toID string, amount int64, key string) *httptest.ResponseRecorder {
	t.Helper()
	body := fmt.Sprintf(`{"to_account_id":%q,"amount_paise":%d}`, toID, amount)
	req := httptest.NewRequest(http.MethodPost, "/api/accounts/transfer", strings.NewReader(body))
	req.Header.Set("Idempotency-Key", key)
	response := httptest.NewRecorder()
	a.transfer(response, req, fromID)
	return response
}

func assertBalance(t *testing.T, db *sql.DB, accountID string, want int64) {
	t.Helper()
	var got int64
	if err := db.QueryRow(`SELECT balance_paise FROM accounts WHERE id=$1`, accountID).Scan(&got); err != nil {
		t.Fatalf("read account balance: %v", err)
	}
	if got != want {
		t.Fatalf("account %s balance = %d paise; want %d", accountID, got, want)
	}
}

func assertTotalBalance(t *testing.T, db *sql.DB, fromID, toID string, want int64) {
	t.Helper()
	var got int64
	if err := db.QueryRow(`SELECT SUM(balance_paise) FROM accounts WHERE id IN ($1,$2)`, fromID, toID).Scan(&got); err != nil {
		t.Fatalf("read total balance: %v", err)
	}
	if got != want {
		t.Fatalf("total balance = %d paise; want %d", got, want)
	}
}

func TestTransferSuccessful(t *testing.T) {
	a, db, fromID, toID := setupTransferTest(t)
	response := runTransferRequest(t, a, fromID, toID, 200)
	if response.Code != http.StatusOK {
		t.Fatalf("transfer status = %d; want %d; response: %s", response.Code, http.StatusOK, response.Body.String())
	}
	assertBalance(t, db, fromID, 300)
	assertBalance(t, db, toID, 300)
}

func TestTransferRefusedForInsufficientFunds(t *testing.T) {
	a, db, fromID, toID := setupTransferTest(t)
	response := runTransferRequest(t, a, fromID, toID, 600)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("transfer status = %d; want %d; response: %s", response.Code, http.StatusBadRequest, response.Body.String())
	}
	assertBalance(t, db, fromID, 500)
	assertBalance(t, db, toID, 100)
}

func TestTransferIdempotencyPreventsDuplicateDebit(t *testing.T) {
	a, db, fromID, toID := setupTransferTest(t)
	key := "same-transfer-retry-" + fromID
	first := runTransferRequestWithKey(t, a, fromID, toID, 200, key)
	if first.Code != http.StatusOK {
		t.Fatalf("first transfer status = %d; want %d; response: %s", first.Code, http.StatusOK, first.Body.String())
	}
	second := runTransferRequestWithKey(t, a, fromID, toID, 200, key)
	if second.Code != http.StatusOK {
		t.Fatalf("repeated transfer status = %d; want %d; response: %s", second.Code, http.StatusOK, second.Body.String())
	}
	if !strings.Contains(second.Body.String(), `"replayed":true`) {
		t.Fatalf("repeated request was not reported as replayed: %s", second.Body.String())
	}
	assertBalance(t, db, fromID, 300)
	assertBalance(t, db, toID, 300)
}

func TestConcurrentTransfersConserveMoney(t *testing.T) {
	a, db, fromID, toID := setupTransferTest(t)
	const transferCount = 8
	const amount = 100
	assertTotalBalance(t, db, fromID, toID, 600)

	type result struct {
		status int
		body   string
	}
	start := make(chan struct{})
	results := make(chan result, transferCount)
	var wg sync.WaitGroup
	for i := 0; i < transferCount; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			key := fmt.Sprintf("concurrent-%s-%d", fromID, i)
			response := runTransferRequestWithKey(t, a, fromID, toID, amount, key)
			results <- result{status: response.Code, body: response.Body.String()}
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)

	succeeded, refused := 0, 0
	for result := range results {
		switch result.status {
		case http.StatusOK:
			succeeded++
		case http.StatusBadRequest:
			refused++
		default:
			t.Errorf("unexpected concurrent transfer status %d: %s", result.status, result.body)
		}
	}
	if succeeded != 5 || refused != 3 {
		t.Errorf("concurrent transfers: got %d successful and %d refused; want 5 successful and 3 refused", succeeded, refused)
	}
	assertBalance(t, db, fromID, 0)
	assertBalance(t, db, toID, 600)
	assertTotalBalance(t, db, fromID, toID, 600)
}
