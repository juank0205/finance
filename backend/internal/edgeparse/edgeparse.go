// Package edgeparse turns pending raw events in the Pi's database into transactions. Each event is
// settled in its own transaction: it becomes parsed (with its transaction), failed (with the reason,
// for review in the dashboard) or ignored (another app, or a payment already recorded).
//
// Nothing here logs notification content: the reason a parse failed stays in the database, which is
// encrypted, and only event ids and statuses reach the container logs.
package edgeparse

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"finance/internal/edgedb"
	"finance/internal/transaction"
	"finance/internal/wallet"
)

// BatchSize caps how many events one pass reads, so a backlog is worked through in steps.
const BatchSize = 100

// Status is where a raw event ends up.
type Status string

const (
	Parsed  Status = "parsed"
	Failed  Status = "failed"
	Ignored Status = "ignored"
)

// Result counts what a pass did.
type Result struct {
	Parsed, Failed, Ignored int
}

// Total is the number of events the pass settled.
func (r Result) Total() int { return r.Parsed + r.Failed + r.Ignored }

// Run parses pending events until ctx ends, checking for new ones every interval. A pass that fails
// (the database is locked for too long, the disk is full) is logged and retried on the next tick.
func Run(ctx context.Context, db *sql.DB, interval time.Duration) error {
	for {
		for {
			r, err := Pass(ctx, db)
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				slog.Error("parse pass failed", "err", err)
				break
			}
			if r.Total() > 0 {
				slog.Info("parsed events", "parsed", r.Parsed, "failed", r.Failed, "ignored", r.Ignored)
			}
			if r.Total() < BatchSize {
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

// Pass settles up to BatchSize pending events, oldest first.
func Pass(ctx context.Context, db *sql.DB) (Result, error) {
	type pending struct {
		id      int64
		source  string
		payload string
	}
	rows, err := db.QueryContext(ctx,
		`SELECT id, source, payload FROM raw_events WHERE status = 'pending' ORDER BY received_at, id LIMIT ?`, BatchSize)
	if err != nil {
		return Result{}, err
	}
	var batch []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.id, &p.source, &p.payload); err != nil {
			rows.Close()
			return Result{}, err
		}
		batch = append(batch, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Result{}, err
	}

	var r Result
	for _, p := range batch {
		status, err := settle(ctx, db, p.id, p.source, p.payload)
		if err != nil {
			return r, fmt.Errorf("raw event %d: %w", p.id, err)
		}
		slog.Debug("raw event settled", "id", p.id, "status", status)
		switch status {
		case Parsed:
			r.Parsed++
		case Failed:
			r.Failed++
		case Ignored:
			r.Ignored++
		}
	}
	return r, nil
}

// settle parses one event and records the outcome atomically. A returned error is a database problem;
// the event stays pending and is tried again.
func settle(ctx context.Context, db *sql.DB, id int64, source, payload string) (Status, error) {
	t, parseErr := parse(source, payload)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	status, reason := Parsed, ""
	switch {
	case errors.Is(parseErr, wallet.ErrNotWallet):
		status, reason = Ignored, parseErr.Error()
	case parseErr != nil:
		status, reason = Failed, parseErr.Error()
	default:
		var dup int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM transactions WHERE dedup_key = ?`, t.DedupKey).Scan(&dup)
		switch {
		case err == nil:
			status, reason = Ignored, fmt.Sprintf("duplicate of transaction %d", dup)
		case errors.Is(err, sql.ErrNoRows):
			if err := insert(ctx, tx, id, t); err != nil {
				return "", err
			}
		default:
			return "", err
		}
	}

	res, err := tx.ExecContext(ctx, `UPDATE raw_events SET status = ?, error = ? WHERE id = ? AND status = 'pending'`,
		string(status), sql.NullString{String: reason, Valid: reason != ""}, id)
	if err != nil {
		return "", err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return "", fmt.Errorf("event no longer pending (updated %d rows, %v)", n, err)
	}
	return status, tx.Commit()
}

func parse(source, payload string) (transaction.Transaction, error) {
	if transaction.Source(source) != transaction.SourceWallet {
		return transaction.Transaction{}, fmt.Errorf("unknown source %q", source)
	}
	var e wallet.Event
	if err := json.Unmarshal([]byte(payload), &e); err != nil {
		return transaction.Transaction{}, fmt.Errorf("payload: %w", err)
	}
	return wallet.Parse(e)
}

func insert(ctx context.Context, tx *sql.Tx, rawID int64, t transaction.Transaction) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO transactions
		(raw_event_id, kind, occurred_at, amount_minor, currency, merchant, card_last4, source, dedup_key)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rawID, string(t.Kind), t.OccurredAt.UTC().Format(edgedb.TimeLayout), t.AmountMinor, t.Currency,
		t.Merchant, sql.NullString{String: t.CardLast4, Valid: t.CardLast4 != ""}, string(t.Source), t.DedupKey)
	return err
}
