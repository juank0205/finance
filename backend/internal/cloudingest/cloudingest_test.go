package cloudingest

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"finance/internal/ledger"
	"finance/internal/outbox"
	"finance/internal/transaction"
)

// eur converts nothing: everything in these tests is in EUR.
type eur struct{}

func (eur) Rate(_ context.Context, _, from, to string) (float64, error) {
	if from != "EUR" || to != "EUR" {
		return 0, errors.New("no rate")
	}
	return 1, nil
}

func service(t *testing.T) (*ledger.Service, ledger.Store) {
	t.Helper()
	store := ledger.NewMemoryStore()
	s := ledger.NewService(store, time.UTC, "EUR", eur{})
	_, err := s.SaveAccounts(context.Background(), []ledger.Account{{
		ID: "revolut", Name: "Revolut", Kind: ledger.AccountCash, Currency: "EUR", OpeningMinor: 0,
		OpeningDate: "2026-10-01", Cards: []string{"8621"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return s, store
}

// The messages exactly as the uploader writes them.
const paymentJSON = `{"v":1,"type":"transaction","event_id":"` + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" + `",
 "transaction":{"id":"","kind":"expense","occurred_at":"2026-11-27T13:08:16Z","amount_minor":-3025,"currency":"EUR",
 "merchant":"LE DJANGO","card_last4":"8621","source":"google_wallet","dedup_key":"wallet:8621:EUR:3025:2026-11-27T13:08:16Z"}}`

const failedJSON = `{"v":1,"type":"failed","event_id":"` + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" + `",
 "failed":{"received_at":"2026-11-28T19:20:48.512Z","error":"unrecognized payment text \"Your Visa is ready\"",
 "payload":{"title":"Card added","text":"Your Visa is ready"}}}`

func decode(t *testing.T, s string) outbox.Message {
	t.Helper()
	var m outbox.Message
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestBooksPaymentsOnce(t *testing.T) {
	s, store := service(t)
	ctx := context.Background()
	for range 2 { // a retry after a timeout
		if err := Handle(ctx, s, decode(t, paymentJSON)); err != nil {
			t.Fatal(err)
		}
	}
	txs, err := store.TransactionsBetween(ctx, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || len(txs) != 1 {
		t.Fatalf("%d transactions, err=%v; want 1", len(txs), err)
	}
	got := txs[0]
	if got.Account != "revolut" || got.AmountMinor != -3025 || got.Source != transaction.SourceWallet || got.Merchant != "LE DJANGO" {
		t.Errorf("booked %+v", got)
	}
}

func TestKeepsFailedParsesForReview(t *testing.T) {
	s, store := service(t)
	if err := Handle(context.Background(), s, decode(t, failedJSON)); err != nil {
		t.Fatal(err)
	}
	items, err := store.ReviewItems(context.Background())
	if err != nil || len(items) != 1 {
		t.Fatalf("%d items, err=%v", len(items), err)
	}
	if !strings.Contains(items[0].Payload, `"Card added"`) || !strings.Contains(items[0].Error, "Your Visa is ready") {
		t.Errorf("item %+v", items[0])
	}
}

func TestRejectsWhatItCannotUse(t *testing.T) {
	s, _ := service(t)
	for name, m := range map[string]outbox.Message{
		"other version":          {V: 2, Type: outbox.TypeTransaction},
		"unknown type":           {V: 1, Type: "heartbeat"},
		"transaction missing":    {V: 1, Type: outbox.TypeTransaction},
		"failed missing":         {V: 1, Type: outbox.TypeFailed},
		"not a wallet payment":   {V: 1, Type: outbox.TypeTransaction, Transaction: &transaction.Transaction{Source: transaction.SourceManual}},
		"review item without id": {V: 1, Type: outbox.TypeFailed, Failed: &outbox.Failed{ReceivedAt: time.Now(), Payload: []byte(`{}`)}},
	} {
		if err := Handle(context.Background(), s, m); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
