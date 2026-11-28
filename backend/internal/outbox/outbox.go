// Package outbox is the message the Pi's uploader publishes to AWS IoT Core and cloud-ingest reads:
// one parsed transaction, or one notification the parser could not read. It has no dependencies on
// either side, so the Lambda does not link the Pi's database code.
package outbox

import (
	"encoding/json"
	"time"

	"finance/internal/transaction"
)

// Version is the message format; cloud-ingest rejects others.
const Version = 1

const (
	TypeTransaction = "transaction"
	TypeFailed      = "failed"
)

// Message is one item on the wire. Exactly one of Transaction and Failed is set.
type Message struct {
	V    int    `json:"v"`
	Type string `json:"type"` // TypeTransaction or TypeFailed
	// EventID is the phone's fingerprint of the notification it came from: unique across Pis and
	// database resets, so cloud-ingest can key review items on it.
	EventID     string                   `json:"event_id"`
	Transaction *transaction.Transaction `json:"transaction,omitempty"`
	Failed      *Failed                  `json:"failed,omitempty"`
}

// Failed is a raw event the parser could not read.
type Failed struct {
	ReceivedAt time.Time       `json:"received_at"`
	Error      string          `json:"error"`
	Payload    json.RawMessage `json:"payload"` // the notification as the phone sent it
}
