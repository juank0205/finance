// Package uploader sends the Pi's outbox to AWS: parsed transactions, and raw events the parser could
// not read (for review in the dashboard). Each one is published to AWS IoT Core as one message and
// marked synced once IoT Core has accepted it. cloud-ingest stores by dedup key, so publishing the same
// item twice (a crash between publish and mark) is harmless.
//
// It publishes over IoT Core's HTTPS endpoint with the device's X.509 certificate, which needs only the
// standard library and keeps no connection open between passes.
package uploader

import (
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"finance/internal/edgedb"
	"finance/internal/transaction"
)

// BatchSize caps how many items one pass publishes.
const BatchSize = 50

// Version is the message format; cloud-ingest rejects others.
const Version = 1

// Message is one item on the wire. Exactly one of Transaction and Failed is set.
type Message struct {
	V    int    `json:"v"`
	Type string `json:"type"` // "transaction" or "failed"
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

// Publisher delivers one message; an error means it was not accepted and must be retried.
type Publisher interface {
	Publish(ctx context.Context, payload []byte) error
}

// Result counts what a pass published.
type Result struct{ Transactions, Failed int }

// Run publishes the outbox until ctx ends, every interval. A pass that fails (no internet, IoT Core
// refusing) is logged and retried on the next tick; nothing is lost, the rows stay unsynced.
func Run(ctx context.Context, db *sql.DB, pub Publisher, interval time.Duration) error {
	for {
		for {
			r, err := Pass(ctx, db, pub)
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				slog.Error("upload pass failed", "err", err)
				break
			}
			if r.Transactions+r.Failed > 0 {
				slog.Info("uploaded", "transactions", r.Transactions, "failed_events", r.Failed)
			}
			if r.Transactions+r.Failed < BatchSize {
				break
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(interval):
		}
	}
}

// Pass publishes up to BatchSize unsynced items, transactions first, oldest first.
func Pass(ctx context.Context, db *sql.DB, pub Publisher) (Result, error) {
	var r Result
	txs, err := unsyncedTransactions(ctx, db, BatchSize)
	if err != nil {
		return r, err
	}
	for _, m := range txs {
		if err := publish(ctx, db, pub, m.msg, "transactions", m.id); err != nil {
			return r, err
		}
		r.Transactions++
	}
	failed, err := unsyncedFailed(ctx, db, BatchSize-len(txs))
	if err != nil {
		return r, err
	}
	for _, m := range failed {
		if err := publish(ctx, db, pub, m.msg, "raw_events", m.id); err != nil {
			return r, err
		}
		r.Failed++
	}
	return r, nil
}

type outgoing struct {
	id  int64
	msg Message
}

func publish(ctx context.Context, db *sql.DB, pub Publisher, m Message, table string, id int64) error {
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := pub.Publish(ctx, body); err != nil {
		return fmt.Errorf("publish %s %d: %w", table, id, err)
	}
	// table is one of two constants above, never input.
	_, err = db.ExecContext(ctx, `UPDATE `+table+` SET synced_at = ? WHERE id = ?`,
		time.Now().UTC().Format(edgedb.TimeLayout), id)
	return err
}

func unsyncedTransactions(ctx context.Context, db *sql.DB, limit int) ([]outgoing, error) {
	rows, err := db.QueryContext(ctx, `SELECT t.id, r.event_id, t.kind, t.occurred_at, t.amount_minor, t.currency,
			t.merchant, coalesce(t.card_last4, ''), t.source, t.dedup_key
		FROM transactions t JOIN raw_events r ON r.id = t.raw_event_id
		WHERE t.synced_at IS NULL ORDER BY t.id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []outgoing
	for rows.Next() {
		var o outgoing
		var t transaction.Transaction
		var kind, occurred, source string
		if err := rows.Scan(&o.id, &o.msg.EventID, &kind, &occurred, &t.AmountMinor, &t.Currency,
			&t.Merchant, &t.CardLast4, &source, &t.DedupKey); err != nil {
			return nil, err
		}
		if t.OccurredAt, err = time.Parse(edgedb.TimeLayout, occurred); err != nil {
			return nil, fmt.Errorf("transaction %d occurred_at: %w", o.id, err)
		}
		t.Kind, t.Source = transaction.Kind(kind), transaction.Source(source)
		o.msg.V, o.msg.Type, o.msg.Transaction = Version, "transaction", &t
		out = append(out, o)
	}
	return out, rows.Err()
}

func unsyncedFailed(ctx context.Context, db *sql.DB, limit int) ([]outgoing, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT id, event_id, received_at, coalesce(error, ''), payload
		FROM raw_events WHERE status = 'failed' AND synced_at IS NULL ORDER BY received_at, id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []outgoing
	for rows.Next() {
		var o outgoing
		var f Failed
		var received, payload string
		if err := rows.Scan(&o.id, &o.msg.EventID, &received, &f.Error, &payload); err != nil {
			return nil, err
		}
		if f.ReceivedAt, err = time.Parse(edgedb.TimeLayout, received); err != nil {
			return nil, fmt.Errorf("raw event %d received_at: %w", o.id, err)
		}
		f.Payload = json.RawMessage(payload)
		o.msg.V, o.msg.Type, o.msg.Failed = Version, "failed", &f
		out = append(out, o)
	}
	return out, rows.Err()
}

// IoTPublisher publishes to one IoT Core topic over HTTPS (port 8443, X.509 client certificate).
// The device's IoT policy allows publishing to that topic only.
type IoTPublisher struct {
	url    string
	client *http.Client
}

// NewIoTPublisher builds a publisher for endpoint (the account's iot:Data-ATS host) and topic.
// The server is checked against the system roots (Amazon Root CA).
func NewIoTPublisher(endpoint, topic string, cert tls.Certificate) (*IoTPublisher, error) {
	if endpoint == "" || topic == "" {
		return nil, errors.New("IoT endpoint and topic are required")
	}
	u := url.URL{Scheme: "https", Host: endpoint + ":8443", Path: "/topics/" + topic, RawQuery: "qos=1"}
	return &IoTPublisher{
		url: u.String(),
		client: &http.Client{
			Timeout: 20 * time.Second,
			Transport: &http.Transport{TLSClientConfig: &tls.Config{
				MinVersion:   tls.VersionTLS12,
				Certificates: []tls.Certificate{cert},
			}},
		},
	}, nil
}

func (p *IoTPublisher) Publish(ctx context.Context, payload []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("IoT Core answered %s: %s", resp.Status, msg)
	}
	return nil
}
