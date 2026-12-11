# Wallet API

A small Go wallet service with a plain HTML frontend and PostgreSQL storage. Account balances are integer paise. Passwords are salted and hashed with PBKDF2-HMAC-SHA256; the server-side pepper is read from `PASSWORD_SECRET`.

## Run the app and database with Docker

Evaluators do not need to install or maintain PostgreSQL separately. Docker Compose starts three containers: the Go application, PostgreSQL, and Adminer, a browser-based database client that supports PostgreSQL. The database data is kept in the `wallet_data` Docker volume. PostgreSQL is reachable only inside the Compose network; Adminer is bound to localhost for local evaluation.

Requirements: Docker Desktop (or Docker Engine) with the Compose plugin.

1. In the project directory, copy the example environment file:

   ```sh
   cp .env.example .env
   ```

   PowerShell equivalent:

   ```powershell
   Copy-Item .env.example .env
   ```

2. Edit `.env` and set `PASSWORD_SECRET` to a long random value. The sample PostgreSQL credentials are for local evaluation only; evaluators do not need to create a database themselves. If you change the PostgreSQL password, use URL-safe characters.
3. Build and start the app, database, and Adminer:

   ```sh
   docker compose up --build
   ```

4. Open <http://localhost:8080> in a browser. Create an account, then log in to deposit or transfer money. The **Database** link in the page header opens Adminer at <http://localhost:8081>.

In Adminer, connect with **System:** PostgreSQL, **Server:** `db`, **Username:** the `POSTGRES_USER` from `.env`, **Password:** the `POSTGRES_PASSWORD` from `.env`, and **Database:** the `POSTGRES_DB` from `.env`. The sample values are `wallet` for all three. Select the `public` schema to browse the real tables and records. Adminer provides direct database access, so it can view or modify data; keep it for local evaluation and do not expose its port publicly.

Stop the containers with `Ctrl+C`, or run `docker compose down`. The named `wallet_data` volume remains, so the database survives a normal stop and restart. To erase the local database and all wallet data, run `docker compose down -v`.

## Run the transfer tests

The PostgreSQL integration tests cover a successful transfer, an insufficient-funds transfer, an idempotency-key replay, and concurrent transfers. The concurrency test checks that only the transfers covered by the sender's funds succeed and that the total balance is conserved. Run them through the Compose test profile:

```sh
docker compose --profile test run --build --rm tests
```

The command starts the Compose PostgreSQL service if needed, runs the Go tests against it, and removes the temporary test runner when finished. Test accounts and their transfer records use random IDs and are deleted after each test. You can also run `go test ./...` locally after setting `TEST_DATABASE_URL` to a PostgreSQL database; tests are skipped if it is unset.

## Run the Go app against an existing PostgreSQL database

This is optional; the Docker Compose setup above is self-contained. For a separately managed database, create an empty database and set `DATABASE_URL` to its connection string, along with `PASSWORD_SECRET` and optionally `PORT`, then run `go run .`. The service creates its tables at startup. Do not commit `.env` or real credentials.

## API routes

All request and response bodies use JSON. Amounts are positive integer paise. The browser UI sends the session cookie automatically.

| Method | Route | Purpose | Auth |
| --- | --- | --- | --- |
| POST | `/api/accounts` | Create an account with `username` and `password` | No |
| POST | `/api/login` | Log in with `username` and `password` | No |
| GET | `/api/session` | Restore the current signed-in account after a page refresh | Cookie |
| POST | `/api/logout` | End the current session | Yes |
| POST | `/api/accounts/deposit` | Deposit `amount_paise` | Yes |
| GET | `/api/accounts/{id}` | Read the signed-in account's information | Yes; own account only |
| POST | `/api/accounts/transfer` | Transfer `amount_paise` to `to_account_id`; requires an `Idempotency-Key` header | Yes |

Example create request:

```sh
curl -i -X POST http://localhost:8080/api/accounts \
  -H 'Content-Type: application/json' \
  -d '{"username":"alice","password":"correct-horse-battery"}'
```

The browser asks for deposit and transfer amounts in rupees, then converts them to integer paise for the API. Login returns an HttpOnly session cookie. The browser checks `/api/session` on page load, so refreshing restores the signed-in account. Pass the cookie to authenticated routes when using a command-line client. Transfers can send to any existing account ID and return the sender's updated account. Every transfer requires an `Idempotency-Key`; reusing the same key and payload returns the prior result without applying the transfer again, while using the key for a different payload returns a conflict. Transfer keys and account changes are recorded atomically in the `transfers` table. Transfers run in a database transaction, lock both accounts in ID order, and reject insufficient funds. Account IDs are random positive integers serialized and stored as decimal strings (`TEXT`), with PostgreSQL enforcing uniqueness. This avoids numeric precision limits in browsers and makes the identifier representation portable. The startup migration converts IDs from the earlier `BIGINT` version to text.

## Notes

Sessions are stored in PostgreSQL and expire after 24 hours. Password hashing uses the Go standard library; for production, prefer a maintained password-hashing package such as Argon2id or bcrypt, add rate limiting and CSRF protection, and use HTTPS.

One thing I would change with more time: add a ledger history with richer transfer auditing and pagination.
