package wallet

import (
	"errors"
	"testing"
	"time"

	"finance/internal/transaction"
)

// posted is when the first real sample was posted (Paris, 2026-11-26 10:04:29).
var posted = time.Date(2026, 11, 26, 9, 4, 29, 512_000_000, time.UTC)

func event(title, text string) Event {
	return Event{
		Package:   Package,
		ChannelID: "tapandpay.transactions.low",
		PostedAt:  posted,
		Title:     title,
		Text:      text,
	}
}

func TestParseRealSamples(t *testing.T) {
	tests := []struct {
		title, text string
		want        transaction.Transaction
	}{
		{
			title: "ECOLE DES MINES",
			text:  "€1.10 with Visa Lifemiles ••0392",
			want: transaction.Transaction{
				Kind: transaction.KindExpense, OccurredAt: posted.Truncate(time.Second), AmountMinor: -110,
				Currency: "EUR", Merchant: "ECOLE DES MINES", CardLast4: "0392", Source: transaction.SourceWallet,
				DedupKey: "wallet:0392:EUR:110:2026-11-26T09:04:29Z",
			},
		},
		{
			title: "LE DJANGO",
			text:  "€30.25 with Revolut Mastercard ••8621",
			want: transaction.Transaction{
				Kind: transaction.KindExpense, OccurredAt: posted.Truncate(time.Second), AmountMinor: -3025,
				Currency: "EUR", Merchant: "LE DJANGO", CardLast4: "8621", Source: transaction.SourceWallet,
				DedupKey: "wallet:8621:EUR:3025:2026-11-26T09:04:29Z",
			},
		},
	}
	for _, tt := range tests {
		got, err := Parse(event(tt.title, tt.text))
		if err != nil {
			t.Errorf("Parse(%q): %v", tt.text, err)
			continue
		}
		if got != tt.want {
			t.Errorf("Parse(%q)\n got %+v\nwant %+v", tt.text, got, tt.want)
		}
	}
}

func TestParseAmounts(t *testing.T) {
	tests := []struct {
		text string
		want int64
	}{
		{"€0.99 with Visa Lifemiles ••0392", -99},
		{"€1,234.56 with Visa Lifemiles ••0392", -123456},
		{"€1234.56 with Visa Lifemiles ••0392", -123456},
		{"€12,345,678.00 with Visa Lifemiles ••0392", -1234567800},
	}
	for _, tt := range tests {
		got, err := Parse(event("SHOP", tt.text))
		if err != nil {
			t.Errorf("Parse(%q): %v", tt.text, err)
			continue
		}
		if got.AmountMinor != tt.want {
			t.Errorf("Parse(%q) amount = %d, want %d", tt.text, got.AmountMinor, tt.want)
		}
	}
}

func TestParseMerchantWhitespace(t *testing.T) {
	got, err := Parse(event("  LE   DJANGO \n", "€30.25 with Revolut Mastercard ••8621"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Merchant != "LE DJANGO" {
		t.Errorf("merchant = %q", got.Merchant)
	}
}

func TestParseRejects(t *testing.T) {
	tests := []struct {
		name string
		e    Event
	}{
		{"dollar is ambiguous", event("SHOP", "$30.25 with Visa Lifemiles ••0392")},
		{"unknown text", event("Card added", "Your Visa is ready to use")},
		{"no decimals", event("SHOP", "€30 with Visa Lifemiles ••0392")},
		{"bad thousands", event("SHOP", "€1,23.45 with Visa Lifemiles ••0392")},
		{"comma decimals", event("SHOP", "€30,25 with Visa Lifemiles ••0392")},
		{"short last4", event("SHOP", "€30.25 with Visa Lifemiles ••392")},
		{"zero amount", event("SHOP", "€0.00 with Visa Lifemiles ••0392")},
		{"empty title", event("  ", "€30.25 with Visa Lifemiles ••0392")},
		{"missing time", func() Event {
			e := event("SHOP", "€30.25 with Visa Lifemiles ••0392")
			e.PostedAt = time.Time{}
			return e
		}()},
	}
	for _, tt := range tests {
		if got, err := Parse(tt.e); err == nil || errors.Is(err, ErrNotWallet) {
			t.Errorf("%s: Parse = %+v, %v; want a parse error", tt.name, got, err)
		}
	}
}

func TestParseOtherApp(t *testing.T) {
	e := event("LE DJANGO", "€30.25 with Revolut Mastercard ••8621")
	e.Package = "com.android.shell"
	if _, err := Parse(e); !errors.Is(err, ErrNotWallet) {
		t.Errorf("err = %v, want ErrNotWallet", err)
	}
}

func TestDedupKeyIgnoresSubSecond(t *testing.T) {
	a := event("LE DJANGO", "€30.25 with Revolut Mastercard ••8621")
	b := a
	b.PostedAt = a.PostedAt.Add(300 * time.Millisecond)
	ta, _ := Parse(a)
	tb, _ := Parse(b)
	if ta.DedupKey != tb.DedupKey {
		t.Errorf("keys differ: %q vs %q", ta.DedupKey, tb.DedupKey)
	}
}
