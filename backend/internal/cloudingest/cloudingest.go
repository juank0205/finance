// Package cloudingest handles one message from the Pi (internal/outbox), as the IoT Core rule
// delivers it to the cloud-ingest Lambda: a parsed card payment is booked in the ledger, a
// notification the Pi could not parse becomes a review item.
//
// An error fails the invocation. The rule invokes the function asynchronously, so Lambda retries it
// twice and then sends the event to the dead-letter queue, where nothing is lost and it can be
// inspected. Both writes are idempotent, so a retry never books a payment twice.
//
// Logs carry event ids and outcomes only: merchants and amounts stay in DynamoDB.
package cloudingest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"finance/internal/ledger"
	"finance/internal/outbox"
	"finance/internal/transaction"
)

// Ledger is what the handler needs from ledger.Service.
type Ledger interface {
	IngestWallet(ctx context.Context, t transaction.Transaction) (bool, error)
	AddReviewItem(ctx context.Context, r ledger.ReviewItem) error
}

// Handle processes one message.
func Handle(ctx context.Context, l Ledger, m outbox.Message) error {
	if m.V != outbox.Version {
		return fmt.Errorf("event %s: unsupported message version %d", m.EventID, m.V)
	}
	switch m.Type {
	case outbox.TypeTransaction:
		if m.Transaction == nil {
			return fmt.Errorf("event %s: transaction message without a transaction", m.EventID)
		}
		created, err := l.IngestWallet(ctx, *m.Transaction)
		if err != nil {
			return fmt.Errorf("event %s: %w", m.EventID, err)
		}
		slog.Info("payment", "event", m.EventID, "created", created)
		return nil
	case outbox.TypeFailed:
		if m.Failed == nil {
			return fmt.Errorf("event %s: failed message without details", m.EventID)
		}
		err := l.AddReviewItem(ctx, ledger.ReviewItem{
			ID:         m.EventID,
			ReceivedAt: m.Failed.ReceivedAt,
			Error:      m.Failed.Error,
			Payload:    string(m.Failed.Payload),
		})
		if err != nil {
			return fmt.Errorf("event %s: %w", m.EventID, err)
		}
		slog.Info("review item", "event", m.EventID)
		return nil
	default:
		return fmt.Errorf("event %s: %w %q", m.EventID, errUnknownType, m.Type)
	}
}

var errUnknownType = errors.New("unknown message type")
