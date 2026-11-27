package edgeparse

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"finance/internal/edgedb"
	"finance/internal/wallet"
)

var posted = time.Date(2026, 11, 26, 9, 4, 29, 512_000_000, time.UTC)

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := edgedb.Open(context.Background(), filepath.Join(t.TempDir(), "edge.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func walletPayload(t *testing.T, pkg, title, text string, at time.Time) string {
	t.Helper()
	b, err := json.Marshal(wallet.Event{
		Package: pkg, ChannelID: "tapandpay.transactions.low", PostedAt: at, Title: title, Text: text,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

var rawSeq int

func addRaw(t *testing.T, db *sql.DB, source, payload string) int64 {
	t.Helper()
	rawSeq++
	res, err := db.Exec(`INSERT INTO raw_events (event_id, source, payload) VALUES (?, ?, ?)`,
		fmt.Sprintf("event-%d", rawSeq), source, payload)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

type rawRow struct {
	status string
	err    sql.NullString
}

func rawStatus(t *testing.T, db *sql.DB, id int64) rawRow {
	t.Helper()
	var r rawRow
	if err := db.QueryRow(`SELECT status, error FROM raw_events WHERE id = ?`, id).Scan(&r.status, &r.err); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestPassSettlesEachKindOfEvent(t *testing.T) {
	db := openDB(t)
	ecole := addRaw(t, db, "google_wallet", walletPayload(t, wallet.Package, "ECOLE DES MINES", "€1.10 with Visa Lifemiles ••0392", posted))
	django := addRaw(t, db, "google_wallet", walletPayload(t, wallet.Package, "LE DJANGO", "€30.25 with Revolut Mastercard ••8621", posted.Add(time.Hour)))
	again := addRaw(t, db, "google_wallet", walletPayload(t, wallet.Package, "LE DJANGO", "€30.25 with Revolut Mastercard ••8621", posted.Add(time.Hour)))
	otherApp := addRaw(t, db, "google_wallet", walletPayload(t, "com.android.shell", "LE DJANGO", "€30.25 with Revolut Mastercard ••8621", posted))
	odd := addRaw(t, db, "google_wallet", walletPayload(t, wallet.Package, "Card added", "Your Visa is ready to use", posted))
	badShape := addRaw(t, db, "google_wallet", `{"package_name": "`+wallet.Package+`", "posted_at": 1764147869512}`)
	unknown := addRaw(t, db, "sms", `{}`)

	r, err := Pass(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	if r != (Result{Parsed: 2, Failed: 3, Ignored: 2}) {
		t.Errorf("result = %+v", r)
	}

	want := map[int64]rawRow{
		ecole:    {status: "parsed"},
		django:   {status: "parsed"},
		again:    {status: "ignored", err: sql.NullString{String: "duplicate of transaction 2", Valid: true}},
		otherApp: {status: "ignored", err: sql.NullString{String: wallet.ErrNotWallet.Error(), Valid: true}},
	}
	for id, w := range want {
		if got := rawStatus(t, db, id); got != w {
			t.Errorf("raw event %d = %+v, want %+v", id, got, w)
		}
	}
	for _, id := range []int64{odd, badShape, unknown} {
		if got := rawStatus(t, db, id); got.status != "failed" || got.err.String == "" {
			t.Errorf("raw event %d = %+v, want failed with a reason", id, got)
		}
	}

	type txRow struct {
		raw                                       int64
		kind, occurred, currency, merchant, last4 string
		amount                                    int64
		source, dedup                             string
	}
	rows, err := db.Query(`SELECT raw_event_id, kind, occurred_at, currency, merchant, card_last4, amount_minor, source, dedup_key
		FROM transactions ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []txRow
	for rows.Next() {
		var x txRow
		if err := rows.Scan(&x.raw, &x.kind, &x.occurred, &x.currency, &x.merchant, &x.last4, &x.amount, &x.source, &x.dedup); err != nil {
			t.Fatal(err)
		}
		got = append(got, x)
	}
	wantTx := []txRow{
		{ecole, "expense", "2026-11-26T09:04:29.000Z", "EUR", "ECOLE DES MINES", "0392", -110, "google_wallet", "wallet:0392:EUR:110:2026-11-26T09:04:29Z"},
		{django, "expense", "2026-11-26T10:04:29.000Z", "EUR", "LE DJANGO", "8621", -3025, "google_wallet", "wallet:8621:EUR:3025:2026-11-26T10:04:29Z"},
	}
	if fmt.Sprint(got) != fmt.Sprint(wantTx) {
		t.Errorf("transactions\n got %+v\nwant %+v", got, wantTx)
	}

	if r, err := Pass(context.Background(), db); err != nil || r.Total() != 0 {
		t.Errorf("second pass = %+v, %v; want nothing left to do", r, err)
	}
}

func TestPassWorksThroughABacklogInBatches(t *testing.T) {
	db := openDB(t)
	for i := range BatchSize + 50 {
		addRaw(t, db, "google_wallet", walletPayload(t, wallet.Package, "SHOP", "€1.00 with Visa Lifemiles ••0392", posted.Add(time.Duration(i)*time.Minute)))
	}
	for _, want := range []int{BatchSize, 50, 0} {
		r, err := Pass(context.Background(), db)
		if err != nil {
			t.Fatal(err)
		}
		if r.Parsed != want || r.Total() != want {
			t.Errorf("pass = %+v, want %d parsed", r, want)
		}
	}
}

func TestRunStopsWithContext(t *testing.T) {
	db := openDB(t)
	id := addRaw(t, db, "google_wallet", walletPayload(t, wallet.Package, "LE DJANGO", "€30.25 with Revolut Mastercard ••8621", posted))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, db, 10*time.Millisecond) }()

	deadline := time.Now().Add(5 * time.Second)
	for rawStatus(t, db, id).status == "pending" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("Run = %v", err)
	}
	if got := rawStatus(t, db, id).status; got != "parsed" {
		t.Errorf("status = %s, want parsed", got)
	}
}
