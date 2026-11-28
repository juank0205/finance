package ledger

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"finance/internal/transaction"
)

func walletPayment(merchant string, amount int64, currency, last4, at string) transaction.Transaction {
	when, err := time.Parse(time.RFC3339, at)
	if err != nil {
		panic(err)
	}
	return transaction.Transaction{
		Kind: transaction.KindExpense, OccurredAt: when, AmountMinor: -amount, Currency: currency,
		Merchant: merchant, CardLast4: last4, Source: transaction.SourceWallet,
		DedupKey: fmt.Sprintf("wallet:%s:%s:%d:%s", last4, currency, amount, when.UTC().Format(time.RFC3339)),
	}
}

func withCards(t *testing.T) (*Service, context.Context) {
	t.Helper()
	s, ctx := withAccounts(t)
	accounts := append([]Account(nil), testAccounts...)
	accounts[0].Cards = []string{"8621"} // the EUR account
	accounts[3].Cards = []string{"0392"} // Visa, in COP
	if _, err := s.SaveAccounts(ctx, accounts); err != nil {
		t.Fatal(err)
	}
	return s, ctx
}

func TestIngestWalletBooksOnTheCardsAccount(t *testing.T) {
	s, ctx := withCards(t)
	p := walletPayment("LE DJANGO", 3025, "EUR", "8621", "2026-11-21T13:08:16Z")
	created, err := s.IngestWallet(ctx, p)
	if err != nil || !created {
		t.Fatalf("ingest = %v, %v", created, err)
	}
	got, err := s.store.Transaction(ctx, walletID(p.DedupKey))
	if err != nil {
		t.Fatal(err)
	}
	if got.Account != "sg" || got.AccountMinor != -3025 || got.BaseMinor != -3025 || got.CardLast4 != "8621" ||
		got.Source != transaction.SourceWallet || got.DedupKey != p.DedupKey || got.Category != "other" {
		t.Errorf("booked %+v", got)
	}

	// A Visa (COP) payment in EUR is converted into the account's currency.
	visa := walletPayment("ECOLE DES MINES", 110, "EUR", "0392", "2026-11-20T09:04:29Z")
	if _, err := s.IngestWallet(ctx, visa); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.store.Transaction(ctx, walletID(visa.DedupKey)); got.Account != "visa" || got.AccountMinor != -440000 {
		t.Errorf("visa payment %+v", got)
	}

	// No account claims the card: booked without an account, so no balance moves.
	other := walletPayment("KIOSK", 200, "EUR", "9999", "2026-11-21T10:00:00Z")
	if _, err := s.IngestWallet(ctx, other); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.store.Transaction(ctx, walletID(other.DedupKey)); got.Account != "" {
		t.Errorf("unknown card booked on %q", got.Account)
	}
}

func TestIngestWalletIsIdempotent(t *testing.T) {
	s, ctx := withCards(t)
	p := walletPayment("LE DJANGO", 3025, "EUR", "8621", "2026-11-21T13:08:16Z")
	if created, err := s.IngestWallet(ctx, p); err != nil || !created {
		t.Fatalf("first = %v, %v", created, err)
	}
	if created, err := s.IngestWallet(ctx, p); err != nil || created {
		t.Errorf("second = %v, %v; want already booked", created, err)
	}
	txs := mustTransactions(t, s, "2026-11")
	if len(txs) != 1 {
		t.Errorf("%d entries, want 1", len(txs))
	}
}

func TestIngestWalletLearnsTheMerchantsCategory(t *testing.T) {
	s, ctx := withCards(t)
	first := walletPayment("LE DJANGO", 3025, "EUR", "8621", "2026-11-10T13:08:16Z")
	if _, err := s.IngestWallet(ctx, first); err != nil {
		t.Fatal(err)
	}
	// The person recategorizes it once...
	id := walletID(first.DedupKey)
	in := TransactionInput{
		Kind: transaction.KindExpense, AmountMinor: 3025, Currency: "EUR", OccurredAt: "2026-11-10T13:08:16Z",
		Merchant: "LE DJANGO", Category: "groceries", Account: "sg",
	}
	if _, err := s.UpdateTransaction(ctx, id, in); err != nil {
		t.Fatal(err)
	}
	// ...and the next payment there follows, whatever the spacing or case.
	next := walletPayment("Le  Django", 1250, "EUR", "8621", "2026-11-21T19:00:00Z")
	if _, err := s.IngestWallet(ctx, next); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.store.Transaction(ctx, walletID(next.DedupKey)); got.Category != "groceries" {
		t.Errorf("category = %q, want groceries", got.Category)
	}
}

func TestIngestWalletRejectsWhatIsNotAWalletPayment(t *testing.T) {
	s, ctx := withCards(t)
	ok := walletPayment("LE DJANGO", 3025, "EUR", "8621", "2026-11-21T13:08:16Z")
	bad := map[string]func(*transaction.Transaction){
		"manual source":  func(t *transaction.Transaction) { t.Source = transaction.SourceManual },
		"income":         func(t *transaction.Transaction) { t.Kind = transaction.KindIncome },
		"money in":       func(t *transaction.Transaction) { t.AmountMinor = 3025 },
		"other dedup":    func(t *transaction.Transaction) { t.DedupKey = "import:x" },
		"bad card":       func(t *transaction.Transaction) { t.CardLast4 = "86x1" },
		"unknown money":  func(t *transaction.Transaction) { t.Currency = "XXX1" },
		"in the future":  func(t *transaction.Transaction) { t.OccurredAt = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) },
		"no merchant":    func(t *transaction.Transaction) { t.Merchant = " " },
		"no time":        func(t *transaction.Transaction) { t.OccurredAt = time.Time{} },
		"huge dedup key": func(t *transaction.Transaction) { t.DedupKey = "wallet:" + strings.Repeat("x", 300) },
	}
	for name, change := range bad {
		p := ok
		change(&p)
		var verr ValidationError
		if _, err := s.IngestWallet(ctx, p); !errors.As(err, &verr) {
			t.Errorf("%s: err = %v, want a validation error", name, err)
		}
	}
}

func TestAccountCards(t *testing.T) {
	s, ctx := withAccounts(t)
	accounts := append([]Account(nil), testAccounts...)
	accounts[0].Cards = []string{" 8621 "}
	got, err := s.SaveAccounts(ctx, accounts)
	if err != nil || got[0].Cards[0] != "8621" {
		t.Fatalf("save = %+v, %v", got, err)
	}
	for name, cards := range map[string][2][]string{
		"not 4 digits":      {{"862"}, nil},
		"letters":           {{"86a1"}, nil},
		"on two accounts":   {{"8621"}, {"8621"}},
		"too many on one":   {{"1111", "2222", "3333", "4444", "5555", "6666"}, nil},
		"twice on the same": {{"8621", "8621"}, nil},
	} {
		list := append([]Account(nil), testAccounts...)
		list[0].Cards, list[1].Cards = cards[0], cards[1]
		var verr ValidationError
		if _, err := s.SaveAccounts(ctx, list); !errors.As(err, &verr) {
			t.Errorf("%s: err = %v, want a validation error", name, err)
		}
	}
}

func TestAddReviewItem(t *testing.T) {
	s, ctx := withAccounts(t)
	r := ReviewItem{
		ID: strings.Repeat("b", 64), ReceivedAt: time.Date(2026, 11, 28, 20, 20, 48, 0, paris),
		Error: "unrecognized payment text", Payload: `{"title":"Card added"}`,
	}
	if err := s.AddReviewItem(ctx, r); err != nil {
		t.Fatal(err)
	}
	got, err := s.store.ReviewItems(ctx)
	if err != nil || len(got) != 1 || got[0].ReceivedAt.Location() != time.UTC {
		t.Errorf("stored %+v, %v", got, err)
	}
	for name, change := range map[string]func(*ReviewItem){
		"bad id":     func(r *ReviewItem) { r.ID = "x" },
		"no time":    func(r *ReviewItem) { r.ReceivedAt = time.Time{} },
		"no payload": func(r *ReviewItem) { r.Payload = "" },
		"too big":    func(r *ReviewItem) { r.Payload = strings.Repeat("x", 16<<10+1) },
	} {
		bad := r
		change(&bad)
		if err := s.AddReviewItem(ctx, bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
