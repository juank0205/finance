package ledger

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
	"time"

	"finance/internal/transaction"
)

// merchantMemory is how far back IngestWallet looks for an earlier entry with the same merchant.
const merchantMemory = 2 * 365 * 24 * time.Hour

var fingerprintRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// walletID derives the id from the dedup key, so a payment the Pi sends twice is stored once.
func walletID(dedup string) string {
	sum := sha256.Sum256([]byte(dedup))
	return "w-" + hex.EncodeToString(sum[:13])
}

// IngestWallet books a card payment the Pi parsed from a Google Wallet notification. The account is
// the one whose cards include the payment's card (none if no account claims it), and the category is
// that of the latest earlier entry with the same merchant, or the default one. created is false when
// the payment was already booked.
func (s *Service) IngestWallet(ctx context.Context, t transaction.Transaction) (created bool, err error) {
	if t.Source != transaction.SourceWallet || t.Kind != transaction.KindExpense || t.AmountMinor >= 0 ||
		!strings.HasPrefix(t.DedupKey, "wallet:") || len(t.DedupKey) > 200 || t.OccurredAt.IsZero() {
		return false, ValidationError("Not a Google Wallet card payment")
	}
	if t.CardLast4 != "" && !cardRe.MatchString(t.CardLast4) {
		return false, ValidationError("A card is its last 4 digits")
	}
	cats, err := s.Categories(ctx)
	if err != nil {
		return false, err
	}
	accounts, err := s.store.Accounts(ctx)
	if err != nil {
		return false, err
	}
	in := TransactionInput{
		Kind:        transaction.KindExpense,
		AmountMinor: -t.AmountMinor,
		Currency:    t.Currency,
		OccurredAt:  t.OccurredAt.UTC().Format(time.RFC3339),
		Merchant:    t.Merchant,
	}
	if a := accountForCard(accounts, t.CardLast4); a != nil {
		in.Account = a.ID
	}
	if in.Category, err = s.merchantCategory(ctx, t.Merchant, cats); err != nil {
		return false, err
	}
	f, when, err := validateTransaction(in, cats, accounts, s.tomorrow())
	if err != nil {
		return false, err
	}
	tx, err := s.build(ctx, walletID(t.DedupKey), f, when, transaction.SourceWallet, t.DedupKey)
	if err != nil {
		return false, err
	}
	tx.CardLast4 = t.CardLast4
	switch err := s.store.InsertTransaction(ctx, tx); {
	case errors.Is(err, ErrDuplicate):
		return false, nil
	case err != nil:
		return false, err
	}
	return true, nil
}

// merchantCategory returns the category of the latest expense with the same merchant (ignoring case
// and spacing) whose category still exists, or the default expense category.
func (s *Service) merchantCategory(ctx context.Context, merchant string, cats []Category) (string, error) {
	now := s.now()
	txs, err := s.store.TransactionsBetween(ctx, now.Add(-merchantMemory), s.tomorrow())
	if err != nil {
		return "", err
	}
	want := normalizeMerchant(merchant)
	var best *transaction.Transaction
	for i, t := range txs {
		if t.Kind != transaction.KindExpense || t.Category == "" || normalizeMerchant(t.Merchant) != want ||
			!hasCategory(cats, t.Category, transaction.KindExpense) {
			continue
		}
		if best == nil || t.OccurredAt.After(best.OccurredAt) {
			best = &txs[i]
		}
	}
	if best != nil {
		return best.Category, nil
	}
	return defaultCategory(cats, transaction.KindExpense), nil
}

func normalizeMerchant(m string) string { return strings.ToLower(strings.Join(strings.Fields(m), " ")) }

func hasCategory(cats []Category, id string, kind transaction.Kind) bool {
	for _, c := range cats {
		if c.ID == id && c.Kind == kind {
			return true
		}
	}
	return false
}

// AddReviewItem keeps a notification the Pi could not parse. Sending the same one again replaces it.
func (s *Service) AddReviewItem(ctx context.Context, r ReviewItem) error {
	switch {
	case !fingerprintRe.MatchString(r.ID):
		return ValidationError("A review item's id is the notification's fingerprint")
	case r.ReceivedAt.IsZero():
		return ValidationError("Missing received_at")
	case len(r.Payload) == 0 || len(r.Payload) > 16<<10:
		return ValidationError("Payload must be 1 byte to 16 KiB")
	}
	if len(r.Error) > 1000 {
		r.Error = r.Error[:1000]
	}
	r.ReceivedAt = r.ReceivedAt.UTC()
	return s.store.PutReviewItem(ctx, r)
}
