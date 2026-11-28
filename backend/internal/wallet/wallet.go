// Package wallet turns a Google Wallet payment notification, as the phone captured it, into a
// transaction. It only accepts the layout seen on the real phone; anything else is an error, so the
// raw event is marked failed and shows up for review instead of being guessed at.
//
// Observed layout (English locale):
//
//	title: "LE DJANGO"
//	text:  "€30.25 with Revolut Mastercard ••8621"
package wallet

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"finance/internal/transaction"
)

// Package is Google Wallet's Android package name, confirmed on the real phone.
const Package = "com.google.android.apps.walletnfcrel"

// Event is one notification as the phone sends it: the fields Android posted, untouched. It is also
// the raw_events payload on the Pi, as JSON; posted_at is RFC 3339.
type Event struct {
	// Fingerprint is the phone's SHA-256 (hex) of the notification, the same one it deduplicates on.
	Fingerprint string    `json:"fingerprint"`
	Package     string    `json:"package_name"`
	ChannelID   string    `json:"channel_id"`
	PostedAt    time.Time `json:"posted_at"`
	Title       string    `json:"title"`
	Text        string    `json:"text"`
	BigText     string    `json:"big_text"`
	SubText     string    `json:"sub_text"`
}

// ErrNotWallet means the event came from another app; the raw event is ignored, not failed.
var ErrNotWallet = errors.New("not a Google Wallet notification")

// symbols maps the currency signs seen in notifications to ISO 4217. "$" is left out on purpose: it is
// both USD and COP, so a dollar payment fails and gets reviewed until a real sample shows its layout.
var symbols = map[string]string{
	"€": "EUR",
}

// paymentText matches "<sign><amount> with <card name> ••<last4>". The amount has two decimals and
// may use "," between thousands.
var paymentText = regexp.MustCompile(`^(\D+?)(\d{1,3}(?:,\d{3})*|\d+)\.(\d{2}) with (.+?) ••(\d{4})$`)

// Parse reads a payment notification. The transaction is an expense with a negative amount; the cloud
// assigns the account (from the card) and the category.
func Parse(e Event) (transaction.Transaction, error) {
	if e.Package != Package {
		return transaction.Transaction{}, ErrNotWallet
	}
	merchant := strings.Join(strings.Fields(e.Title), " ")
	if merchant == "" {
		return transaction.Transaction{}, errors.New("empty title, no merchant")
	}
	if e.PostedAt.IsZero() {
		return transaction.Transaction{}, errors.New("missing posted_at")
	}
	m := paymentText.FindStringSubmatch(strings.TrimSpace(e.Text))
	if m == nil {
		return transaction.Transaction{}, fmt.Errorf("unrecognized payment text %q", e.Text)
	}
	currency, ok := symbols[m[1]]
	if !ok {
		return transaction.Transaction{}, fmt.Errorf("unknown currency sign %q", m[1])
	}
	units, err := strconv.ParseInt(strings.ReplaceAll(m[2], ",", ""), 10, 64)
	if err != nil || units > 1e12 {
		return transaction.Transaction{}, fmt.Errorf("amount %q out of range", m[2])
	}
	cents, _ := strconv.ParseInt(m[3], 10, 64) // two digits, always valid
	amount := units*100 + cents
	if amount == 0 {
		return transaction.Transaction{}, errors.New("zero amount")
	}
	last4 := m[5]
	occurred := e.PostedAt.UTC().Truncate(time.Second)

	return transaction.Transaction{
		Kind:        transaction.KindExpense,
		OccurredAt:  occurred,
		AmountMinor: -amount,
		Currency:    currency,
		Merchant:    merchant,
		CardLast4:   last4,
		Source:      transaction.SourceWallet,
		// Wallet gives no payment id. Two identical payments on the same card in the same second are
		// one payment; a re-post at a later time would become a second entry, which is visible and
		// can be deleted, where merging on less would silently lose real payments.
		DedupKey: fmt.Sprintf("wallet:%s:%s:%d:%s", last4, currency, amount, occurred.Format(time.RFC3339)),
	}, nil
}
