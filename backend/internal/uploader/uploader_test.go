package uploader

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"finance/internal/edgedb"
	"finance/internal/edgeparse"
	"finance/internal/outbox"
	"finance/internal/wallet"
)

// fakePublisher records messages and fails from the failAt-th call on (0 = never).
type fakePublisher struct {
	got    []outbox.Message
	calls  int
	failAt int
}

func (f *fakePublisher) Publish(_ context.Context, payload []byte) error {
	f.calls++
	if f.failAt > 0 && f.calls >= f.failAt {
		return errors.New("no internet")
	}
	var m outbox.Message
	if err := json.Unmarshal(payload, &m); err != nil {
		return err
	}
	f.got = append(f.got, m)
	return nil
}

// seed stores raw events as ingest-api would and runs the parser over them.
func seed(t *testing.T) *sql.DB {
	t.Helper()
	db, err := edgedb.Open(context.Background(), filepath.Join(t.TempDir(), "edge.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	posted := time.Date(2026, 11, 27, 13, 8, 16, 0, time.UTC)
	for i, e := range []wallet.Event{
		{Fingerprint: strings.Repeat("a", 64), Package: wallet.Package, PostedAt: posted, Title: "LE DJANGO", Text: "€30.25 with Revolut Mastercard ••8621"},
		{Fingerprint: strings.Repeat("b", 64), Package: wallet.Package, PostedAt: posted, Title: "Card added", Text: "Your Visa is ready"},
		{Fingerprint: strings.Repeat("c", 64), Package: "com.android.shell", PostedAt: posted, Title: "TEST", Text: "ignored"},
	} {
		b, _ := json.Marshal(e)
		if _, err := db.Exec(`INSERT INTO raw_events (event_id, source, payload) VALUES (?, 'google_wallet', ?)`, e.Fingerprint, string(b)); err != nil {
			t.Fatalf("event %d: %v", i, err)
		}
	}
	if r, err := edgeparse.Pass(context.Background(), db); err != nil || r != (edgeparse.Result{Parsed: 1, Failed: 1, Ignored: 1}) {
		t.Fatalf("parse = %+v, %v", r, err)
	}
	return db
}

func unsynced(t *testing.T, db *sql.DB) (txs, failed int) {
	t.Helper()
	if err := db.QueryRow(`SELECT (SELECT count(*) FROM transactions WHERE synced_at IS NULL),
		(SELECT count(*) FROM raw_events WHERE status = 'failed' AND synced_at IS NULL)`).Scan(&txs, &failed); err != nil {
		t.Fatal(err)
	}
	return
}

func TestPassPublishesTransactionsAndFailedEvents(t *testing.T) {
	db := seed(t)
	pub := &fakePublisher{}
	r, err := Pass(context.Background(), db, pub)
	if err != nil || r != (Result{Transactions: 1, Failed: 1}) {
		t.Fatalf("pass = %+v, %v", r, err)
	}

	tx, failed := pub.got[0], pub.got[1]
	if tx.V != outbox.Version || tx.Type != outbox.TypeTransaction || tx.EventID != strings.Repeat("a", 64) || tx.Transaction == nil {
		t.Fatalf("transaction message = %+v", tx)
	}
	got := *tx.Transaction
	if got.Merchant != "LE DJANGO" || got.AmountMinor != -3025 || got.Currency != "EUR" || got.CardLast4 != "8621" ||
		got.Kind != "expense" || got.Source != "google_wallet" || got.DedupKey != "wallet:8621:EUR:3025:2026-11-27T13:08:16Z" ||
		!got.OccurredAt.Equal(time.Date(2026, 11, 27, 13, 8, 16, 0, time.UTC)) {
		t.Errorf("transaction = %+v", got)
	}
	if failed.Type != outbox.TypeFailed || failed.Failed == nil || !strings.Contains(failed.Failed.Error, "Your Visa is ready") ||
		!strings.Contains(string(failed.Failed.Payload), `"title":"Card added"`) {
		t.Errorf("failed message = %+v", failed)
	}

	if txs, f := unsynced(t, db); txs != 0 || f != 0 {
		t.Errorf("left unsynced: %d transactions, %d failed", txs, f)
	}
	if r, err := Pass(context.Background(), db, pub); err != nil || r != (Result{}) {
		t.Errorf("second pass = %+v, %v; want nothing", r, err)
	}
}

func TestPassKeepsWhatWasNotAccepted(t *testing.T) {
	db := seed(t)
	pub := &fakePublisher{failAt: 2} // the transaction goes, the failed event does not
	if _, err := Pass(context.Background(), db, pub); err == nil {
		t.Fatal("pass succeeded")
	}
	if txs, f := unsynced(t, db); txs != 0 || f != 1 {
		t.Errorf("unsynced = %d transactions, %d failed; want 0, 1", txs, f)
	}
	pub.failAt = 0
	if r, err := Pass(context.Background(), db, pub); err != nil || r != (Result{Failed: 1}) {
		t.Errorf("retry = %+v, %v", r, err)
	}
}

func TestIoTPublisher(t *testing.T) {
	var gotPath, gotQuery, gotBody string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		if strings.Contains(gotBody, "refuse") {
			http.Error(w, `{"message":"Forbidden"}`, http.StatusForbidden)
		}
	}))
	defer srv.Close()

	p, err := NewIoTPublisher("example.invalid", "finance/finance-pi/events", tls.Certificate{})
	if err != nil {
		t.Fatal(err)
	}
	if p.url != "https://example.invalid:8443/topics/finance/finance-pi/events?qos=1" {
		t.Errorf("url = %s", p.url)
	}
	p.url = srv.URL + "/topics/finance/finance-pi/events?qos=1"
	p.client = srv.Client()

	if err := p.Publish(context.Background(), []byte(`{"v":1}`)); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/topics/finance/finance-pi/events" || gotQuery != "qos=1" || gotBody != `{"v":1}` {
		t.Errorf("request = %s?%s %s", gotPath, gotQuery, gotBody)
	}
	if err := p.Publish(context.Background(), []byte(`refuse`)); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("refused publish: err = %v", fmt.Sprint(err))
	}
}
