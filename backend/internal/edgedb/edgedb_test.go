package edgedb

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
)

func open(t *testing.T, file string) *sql.DB {
	t.Helper()
	db, err := Open(context.Background(), file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestOpenAppliesSchemaAndPragmas(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "edge.db"))

	var version int
	var journal string
	var fk, syncMode int
	row := db.QueryRow("SELECT user_version, journal_mode, foreign_keys, synchronous " +
		"FROM pragma_user_version, pragma_journal_mode, pragma_foreign_keys, pragma_synchronous")
	if err := row.Scan(&version, &journal, &fk, &syncMode); err != nil {
		t.Fatal(err)
	}
	if version != 1 || journal != "wal" || fk != 1 || syncMode != 2 {
		t.Errorf("user_version=%d journal_mode=%s foreign_keys=%d synchronous=%d; want 1 wal 1 2",
			version, journal, fk, syncMode)
	}

	for _, table := range []string{"raw_events", "transactions"} {
		var n int
		if err := db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = ?", table).Scan(&n); err != nil || n != 1 {
			t.Errorf("table %s: count=%d err=%v", table, n, err)
		}
	}
}

func TestOpenIsIdempotentAndSafeConcurrently(t *testing.T) {
	file := filepath.Join(t.TempDir(), "edge.db")
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 { // more than ingest-api, parser and uploader starting together, to shake out races
		wg.Add(1)
		go func() {
			defer wg.Done()
			db, err := Open(context.Background(), file)
			if err == nil {
				db.Close()
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	open(t, file) // a later start finds nothing to do
}

func TestSchemaRejectsBadRows(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "edge.db"))
	if _, err := db.Exec(`INSERT INTO raw_events (event_id, source, payload) VALUES ('e1', 'google_wallet', '{"title":"LE DJANGO"}')`); err != nil {
		t.Fatalf("valid raw event: %v", err)
	}

	bad := map[string]string{
		"payload not JSON":  `INSERT INTO raw_events (event_id, source, payload) VALUES ('e2', 'google_wallet', 'not json')`,
		"unknown status":    `INSERT INTO raw_events (event_id, source, payload, status) VALUES ('e3', 'google_wallet', '{}', 'done')`,
		"event id reused":   `INSERT INTO raw_events (event_id, source, payload) VALUES ('e1', 'google_wallet', '{}')`,
		"amount not number": `INSERT INTO transactions (occurred_at, amount_minor, currency, merchant, source, dedup_key) VALUES ('2026-11-26T09:04:29.000Z', '30.25', 'EUR', 'X', 'google_wallet', 'k1')`,
		"currency length":   `INSERT INTO transactions (occurred_at, amount_minor, currency, merchant, source, dedup_key) VALUES ('2026-11-26T09:04:29.000Z', -3025, 'EURO', 'X', 'google_wallet', 'k2')`,
		"missing raw event": `INSERT INTO transactions (raw_event_id, occurred_at, amount_minor, currency, merchant, source, dedup_key) VALUES (999, '2026-11-26T09:04:29.000Z', -3025, 'EUR', 'X', 'google_wallet', 'k3')`,
	}
	for name, stmt := range bad {
		if _, err := db.Exec(stmt); err == nil {
			t.Errorf("%s: insert succeeded", name)
		}
	}

	const tx = `INSERT INTO transactions (raw_event_id, occurred_at, amount_minor, currency, merchant, source, dedup_key) VALUES (1, '2026-11-26T09:04:29.000Z', -3025, 'EUR', 'LE DJANGO', 'google_wallet', 'k4')`
	if _, err := db.Exec(tx); err != nil {
		t.Fatalf("valid transaction: %v", err)
	}
	if _, err := db.Exec(tx); err == nil {
		t.Error("duplicate dedup_key accepted")
	}
}
