# Wallet API Take-Home Plan

Build a small wallet service with a Go backend, PostgreSQL persistence, and a lightweight HTML page.

## 1. Set up the project

- Use Go with a small HTTP server (the standard library is sufficient) and organize the API, database access, and static frontend clearly.
- Provide a single-command local startup path, such as `docker compose up --build`, with the Go service and PostgreSQL.
- Configure the database connection through environment variables and keep secrets out of the repository.
- Add database schema creation or migrations for wallet accounts.

## 2. Implement the API

- Create accounts with a zero balance.
- Deposit an amount in paise.
- Transfer paise between two accounts.
- Read an account’s balance.
- Validate positive amounts and reject transfers that would make the sender’s balance negative.
- Store balances as integer paise (for example, PostgreSQL `BIGINT`).

## 3. Keep transfers correct

- Perform each transfer in a PostgreSQL transaction.
- Lock the relevant account rows while checking and updating balances so concurrent transfers can’t overspend or lose money. Lock accounts in a consistent order to reduce deadlock risk.
- Optionally add idempotency keys if time permits.

## 4. Add a small HTML front end

- Serve a simple HTML page from the Go service.
- Provide forms for creating an account, depositing, transferring, and checking a balance.
- Show clear success and error messages, using the API rather than duplicating wallet logic in the page.

## 5. Verify and document

- Add Go tests for a successful transfer and a refused insufficient-funds transfer.
- If time permits, add an integration test that runs concurrent transfers and checks that the sender never goes negative and total balances are conserved.
- Write a README with Go/PostgreSQL setup and run instructions, API examples, and one thing you’d change with more time.

The brief says the core wallet and two transfer tests are enough. Idempotency and a concurrency test are optional. PostgreSQL provides persistence across restarts.
