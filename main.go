package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math/big"
	"net/http"
	"os"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

//go:embed web/*
var webFiles embed.FS

type app struct {
	db     *sql.DB
	pepper []byte
}

type account struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Balance  int64  `json:"balance_paise"`
}

type apiError struct {
	Error string `json:"error"`
}

func main() {
	loadDotEnv(".env")
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		log.Fatal("DATABASE_URL is required")
	}
	secret := os.Getenv("PASSWORD_SECRET")
	if len(secret) < 16 {
		log.Fatal("PASSWORD_SECRET must contain at least 16 characters")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(30 * time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		log.Fatalf("connect to PostgreSQL: %v", err)
	}
	if err := migrate(ctx, db); err != nil {
		log.Fatalf("initialize database: %v", err)
	}
	a := &app{db: db, pepper: []byte(secret)}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/accounts", a.createAccount)
	mux.HandleFunc("POST /api/login", a.login)
	mux.HandleFunc("GET /api/session", a.sessionStatus)
	mux.HandleFunc("POST /api/logout", a.authenticated(a.logout))
	mux.HandleFunc("POST /api/accounts/deposit", a.authenticated(a.deposit))
	mux.HandleFunc("GET /api/accounts/{id}", a.authenticated(a.readAccount))
	mux.HandleFunc("POST /api/accounts/transfer", a.authenticated(a.transfer))
	static, err := fs.Sub(webFiles, "web")
	if err != nil {
		log.Fatal(err)
	}
	mux.Handle("/", http.FileServer(http.FS(static)))
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	server := &http.Server{Addr: ":" + port, Handler: securityHeaders(mux), ReadHeaderTimeout: 5 * time.Second}
	log.Printf("wallet service listening on http://localhost:%s", port)
	log.Fatal(server.ListenAndServe())
}

func migrate(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS accounts (
		id TEXT PRIMARY KEY,
		username TEXT NOT NULL UNIQUE,
		password_hash TEXT NOT NULL,
		password_salt TEXT NOT NULL,
		balance_paise BIGINT NOT NULL DEFAULT 0 CHECK (balance_paise >= 0),
		created_at TIMESTAMPTZ NOT NULL DEFAULT now()
	);
	CREATE TABLE IF NOT EXISTS sessions (
		token_hash TEXT PRIMARY KEY,
		account_id TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
		expires_at TIMESTAMPTZ NOT NULL
	);
	CREATE INDEX IF NOT EXISTS sessions_expiry_idx ON sessions(expires_at);
	ALTER TABLE sessions DROP CONSTRAINT IF EXISTS sessions_account_id_fkey;
	ALTER TABLE accounts ALTER COLUMN id TYPE TEXT USING id::TEXT;
	ALTER TABLE sessions ALTER COLUMN account_id TYPE TEXT USING account_id::TEXT;
	ALTER TABLE sessions ADD CONSTRAINT sessions_account_id_fkey FOREIGN KEY (account_id) REFERENCES accounts(id) ON DELETE CASCADE;
	CREATE TABLE IF NOT EXISTS transfers (
		idempotency_key TEXT PRIMARY KEY,
		from_account_id TEXT NOT NULL REFERENCES accounts(id),
		to_account_id TEXT NOT NULL REFERENCES accounts(id),
		amount_paise BIGINT NOT NULL CHECK (amount_paise > 0),
		created_at TIMESTAMPTZ NOT NULL DEFAULT now()
	);`)
	return err
}

func (a *app) createAccount(w http.ResponseWriter, r *http.Request) {
	var in struct{ Username, Password string }
	if !decode(w, r, &in) {
		return
	}
	in.Username = strings.TrimSpace(in.Username)
	if len(in.Username) < 3 || len(in.Username) > 50 || len(in.Password) < 8 || len(in.Password) > 1024 {
		writeError(w, http.StatusBadRequest, "username must be 3–50 characters and password at least 8 characters")
		return
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		writeError(w, 500, "could not create account")
		return
	}
	hash := passwordHash(in.Password, salt, a.pepper)
	for attempts := 0; attempts < 3; attempts++ {
		id, err := randomID()
		if err != nil {
			writeError(w, 500, "could not create account")
			return
		}
		var got account
		got.ID, got.Username = id, in.Username
		err = a.db.QueryRowContext(r.Context(), `INSERT INTO accounts(id, username, password_hash, password_salt)
			VALUES($1,$2,$3,$4) RETURNING balance_paise`, id, in.Username, hex.EncodeToString(hash), hex.EncodeToString(salt)).Scan(&got.Balance)
		if err == nil {
			writeJSON(w, http.StatusCreated, got)
			return
		}
		if strings.Contains(err.Error(), "accounts_username_key") {
			writeError(w, http.StatusConflict, "username is already taken")
			return
		}
		if !strings.Contains(err.Error(), "accounts_pkey") {
			log.Printf("create account: %v", err)
			writeError(w, 500, "could not create account")
			return
		}
	}
	writeError(w, 500, "could not allocate account id; please retry")
}

func (a *app) login(w http.ResponseWriter, r *http.Request) {
	var in struct{ Username, Password string }
	if !decode(w, r, &in) {
		return
	}
	var got account
	var encodedHash, encodedSalt string
	err := a.db.QueryRowContext(r.Context(), `SELECT id, username, balance_paise, password_hash, password_salt FROM accounts WHERE username=$1`, strings.TrimSpace(in.Username)).Scan(&got.ID, &got.Username, &got.Balance, &encodedHash, &encodedSalt)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	salt, e1 := hex.DecodeString(encodedSalt)
	expected, e2 := hex.DecodeString(encodedHash)
	actual := passwordHash(in.Password, salt, a.pepper)
	if e1 != nil || e2 != nil || !hmac.Equal(actual, expected) {
		writeError(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		writeError(w, 500, "could not start session")
		return
	}
	token := hex.EncodeToString(raw)
	tokenHash := sha256.Sum256([]byte(token))
	_, err = a.db.ExecContext(r.Context(), `INSERT INTO sessions(token_hash, account_id, expires_at) VALUES($1,$2,$3)`, hex.EncodeToString(tokenHash[:]), got.ID, time.Now().Add(24*time.Hour))
	if err != nil {
		writeError(w, 500, "could not start session")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "wallet_session", Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 86400})
	writeJSON(w, 200, got)
}

func (a *app) sessionStatus(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie("wallet_session")
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
		return
	}
	h := sha256.Sum256([]byte(cookie.Value))
	var got account
	err = a.db.QueryRowContext(r.Context(), `SELECT a.id, a.username, a.balance_paise
		FROM sessions s JOIN accounts a ON a.id=s.account_id
		WHERE s.token_hash=$1 AND s.expires_at > now()`, hex.EncodeToString(h[:])).Scan(&got.ID, &got.Username, &got.Balance)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not check session")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": true, "account": got})
}

func (a *app) authenticated(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie("wallet_session")
		if err != nil {
			writeError(w, http.StatusUnauthorized, "please log in first")
			return
		}
		h := sha256.Sum256([]byte(cookie.Value))
		var accountID string
		err = a.db.QueryRowContext(r.Context(), `SELECT account_id FROM sessions WHERE token_hash=$1 AND expires_at > now()`, hex.EncodeToString(h[:])).Scan(&accountID)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "please log in first")
			return
		}
		next(w, r, accountID)
	}
}

func (a *app) logout(w http.ResponseWriter, r *http.Request, accountID string) {
	cookie, _ := r.Cookie("wallet_session")
	h := sha256.Sum256([]byte(cookie.Value))
	if _, err := a.db.ExecContext(r.Context(), `DELETE FROM sessions WHERE token_hash=$1 AND account_id=$2`, hex.EncodeToString(h[:]), accountID); err != nil {
		writeError(w, 500, "could not log out")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "wallet_session", Value: "", Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	writeJSON(w, 200, map[string]string{"status": "logged out"})
}

func (a *app) deposit(w http.ResponseWriter, r *http.Request, accountID string) {
	var in struct {
		Amount int64 `json:"amount_paise"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Amount <= 0 {
		writeError(w, 400, "amount_paise must be a positive integer")
		return
	}
	var got account
	err := a.db.QueryRowContext(r.Context(), `UPDATE accounts SET balance_paise=balance_paise+$1 WHERE id=$2 RETURNING id, username, balance_paise`, in.Amount, accountID).Scan(&got.ID, &got.Username, &got.Balance)
	if err != nil {
		writeError(w, 500, "deposit failed")
		return
	}
	writeJSON(w, 200, got)
}

func (a *app) readAccount(w http.ResponseWriter, r *http.Request, accountID string) {
	id := r.PathValue("id")
	if !validID(id) {
		writeError(w, 400, "invalid account id")
		return
	}
	if id != accountID {
		writeError(w, 403, "you can only read your own account")
		return
	}
	var got account
	err := a.db.QueryRowContext(r.Context(), `SELECT id, username, balance_paise FROM accounts WHERE id=$1`, id).Scan(&got.ID, &got.Username, &got.Balance)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, 404, "account not found")
		return
	}
	if err != nil {
		writeError(w, 500, "could not read account")
		return
	}
	writeJSON(w, 200, got)
}

func (a *app) transfer(w http.ResponseWriter, r *http.Request, fromID string) {
	var in struct {
		ToAccountID string `json:"to_account_id"`
		Amount      int64  `json:"amount_paise"`
	}
	if !decode(w, r, &in) {
		return
	}
	idempotencyKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if !validIdempotencyKey(idempotencyKey) {
		writeError(w, http.StatusBadRequest, "a valid Idempotency-Key header is required")
		return
	}
	if in.Amount <= 0 || !validID(in.ToAccountID) {
		writeError(w, 400, "to_account_id and positive amount_paise are required")
		return
	}
	if fromID == in.ToAccountID {
		writeError(w, 400, "cannot transfer to the same account")
		return
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeError(w, 500, "transfer failed")
		return
	}
	defer tx.Rollback()
	// Always acquire locks by ascending ID, so opposing transfers do not deadlock.
	first, second := fromID, in.ToAccountID
	if first > second {
		first, second = second, first
	}
	rows, err := tx.QueryContext(r.Context(), `SELECT id, balance_paise FROM accounts WHERE id IN ($1,$2) ORDER BY id FOR UPDATE`, first, second)
	if err != nil {
		writeError(w, 500, "transfer failed")
		return
	}
	balances := map[string]int64{}
	for rows.Next() {
		var id string
		var balance int64
		if err = rows.Scan(&id, &balance); err != nil {
			break
		}
		balances[id] = balance
	}
	rowsErr := rows.Err()
	rows.Close()
	if err != nil || rowsErr != nil {
		writeError(w, 500, "transfer failed")
		return
	}
	if len(balances) != 2 {
		writeError(w, 404, "source or destination account not found")
		return
	}
	var insertedKey string
	err = tx.QueryRowContext(r.Context(), `INSERT INTO transfers(idempotency_key, from_account_id, to_account_id, amount_paise)
		VALUES($1,$2,$3,$4) ON CONFLICT (idempotency_key) DO NOTHING RETURNING idempotency_key`, idempotencyKey, fromID, in.ToAccountID, in.Amount).Scan(&insertedKey)
	if errors.Is(err, sql.ErrNoRows) {
		var priorFrom, priorTo string
		var priorAmount int64
		if err = tx.QueryRowContext(r.Context(), `SELECT from_account_id, to_account_id, amount_paise FROM transfers WHERE idempotency_key=$1`, idempotencyKey).Scan(&priorFrom, &priorTo, &priorAmount); err != nil {
			writeError(w, 500, "could not read prior transfer")
			return
		}
		if priorFrom != fromID || priorTo != in.ToAccountID || priorAmount != in.Amount {
			writeError(w, http.StatusConflict, "Idempotency-Key was already used for a different transfer")
			return
		}
		var sender account
		if err = tx.QueryRowContext(r.Context(), `SELECT id, username, balance_paise FROM accounts WHERE id=$1`, fromID).Scan(&sender.ID, &sender.Username, &sender.Balance); err != nil {
			writeError(w, 500, "could not read sender account")
			return
		}
		if err = tx.Commit(); err != nil {
			writeError(w, 500, "could not complete transfer request")
			return
		}
		writeJSON(w, 200, map[string]any{"status": "transferred", "from_account_id": fromID, "to_account_id": in.ToAccountID, "amount_paise": in.Amount, "idempotency_key": idempotencyKey, "replayed": true, "account": sender})
		return
	}
	if err != nil {
		writeError(w, 500, "could not record transfer")
		return
	}
	if balances[fromID] < in.Amount {
		writeError(w, 400, "insufficient funds")
		return
	}
	if _, err = tx.ExecContext(r.Context(), `UPDATE accounts SET balance_paise=balance_paise-$1 WHERE id=$2`, in.Amount, fromID); err == nil {
		_, err = tx.ExecContext(r.Context(), `UPDATE accounts SET balance_paise=balance_paise+$1 WHERE id=$2`, in.Amount, in.ToAccountID)
	}
	if err != nil {
		writeError(w, 500, "transfer failed")
		return
	}
	var sender account
	if err = tx.QueryRowContext(r.Context(), `SELECT id, username, balance_paise FROM accounts WHERE id=$1`, fromID).Scan(&sender.ID, &sender.Username, &sender.Balance); err != nil {
		writeError(w, 500, "transfer failed")
		return
	}
	if err = tx.Commit(); err != nil {
		writeError(w, 500, "transfer failed; please check balances before retrying")
		return
	}
	writeJSON(w, 200, map[string]any{"status": "transferred", "from_account_id": fromID, "to_account_id": in.ToAccountID, "amount_paise": in.Amount, "idempotency_key": idempotencyKey, "replayed": false, "account": sender})
}

func passwordHash(password string, salt, pepper []byte) []byte {
	// PBKDF2-HMAC-SHA256 with a per-user salt and server-side pepper.
	const iterations = 210000
	mac := hmac.New(sha256.New, pepper)
	mac.Write([]byte(password))
	key := mac.Sum(nil)
	block := append(append([]byte{}, salt...), 0, 0, 0, 1)
	mac = hmac.New(sha256.New, key)
	mac.Write(block)
	u := mac.Sum(nil)
	out := append([]byte(nil), u...)
	for i := 1; i < iterations; i++ {
		mac = hmac.New(sha256.New, key)
		mac.Write(u)
		u = mac.Sum(nil)
		for j := range out {
			out[j] ^= u[j]
		}
	}
	return out
}

func randomID() (string, error) {
	// Generate a positive random uint64 and keep its decimal representation as text.
	max := new(big.Int).Lsh(big.NewInt(1), 64)
	n, err := rand.Int(rand.Reader, max)
	if err != nil {
		return "", err
	}
	if n.Sign() == 0 {
		n.SetInt64(1)
	}
	return n.String(), nil
}

func validID(id string) bool {
	if id == "" || len(id) > 20 || id[0] == '0' {
		return false
	}
	for _, ch := range id {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

func validIdempotencyKey(key string) bool {
	if len(key) == 0 || len(key) > 128 {
		return false
	}
	for _, ch := range key {
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || strings.ContainsRune("-_.:", ch) {
			continue
		}
		return false
	}
	return true
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, 400, "invalid JSON request")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("write response: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, apiError{Error: message})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

func loadDotEnv(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key, value = strings.TrimSpace(key), strings.Trim(strings.TrimSpace(value), "\"'")
		if _, exists := os.LookupEnv(key); !exists {
			if err := os.Setenv(key, value); err != nil {
				fmt.Fprintln(os.Stderr, "could not read .env value")
			}
		}
	}
}
