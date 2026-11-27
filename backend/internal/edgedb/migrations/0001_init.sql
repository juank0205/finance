-- Edge (Pi) SQLite schema. The Pi only automates ingestion: it keeps raw phone events and an outbox of
-- parsed transactions until AWS acknowledges them. Categories, notes and manual entries live in the cloud.
-- Times are UTC text in one fixed layout, 2026-11-26T09:04:29.512Z, so they sort as strings.

-- Exactly what the phone sent, kept so parsers can be fixed and re-run without data loss.
CREATE TABLE raw_events (
    id          INTEGER PRIMARY KEY,
    event_id    TEXT    NOT NULL UNIQUE,       -- the sender's id for the event; a retry is stored once
    received_at TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    source      TEXT    NOT NULL,
    payload     TEXT    NOT NULL CHECK (json_valid(payload)),
    status      TEXT    NOT NULL DEFAULT 'pending'
                CHECK (status IN ('pending', 'parsed', 'failed', 'ignored')),
    error       TEXT,
    synced_at   TEXT                           -- failed events are uploaded too, for review in the dashboard
) STRICT;
CREATE INDEX raw_events_pending ON raw_events (received_at) WHERE status = 'pending';
CREATE INDEX raw_events_failed_unsynced ON raw_events (received_at) WHERE status = 'failed' AND synced_at IS NULL;

CREATE TABLE transactions (
    id           INTEGER PRIMARY KEY,
    raw_event_id INTEGER REFERENCES raw_events (id),
    kind         TEXT    NOT NULL DEFAULT 'expense'
                 CHECK (kind IN ('expense', 'income', 'investment')),
    occurred_at  TEXT    NOT NULL,
    amount_minor INTEGER NOT NULL,             -- cents; negative = money out
    currency     TEXT    NOT NULL CHECK (length(currency) = 3),
    merchant     TEXT    NOT NULL,
    card_last4   TEXT    CHECK (length(card_last4) = 4),
    source       TEXT    NOT NULL,
    dedup_key    TEXT    NOT NULL UNIQUE,
    synced_at    TEXT                          -- NULL until uploaded to AWS
) STRICT;
CREATE INDEX transactions_unsynced ON transactions (occurred_at) WHERE synced_at IS NULL;
