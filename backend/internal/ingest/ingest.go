// Package ingest receives notification events from the phone and stores them as pending raw events.
// Caddy has already checked the phone's client certificate; this checks the request's signature, so a
// leaked certificate alone cannot post events, and keeps the body as received for the parser.
//
// Protocol, POST /v1/events with a JSON wallet.Event body (at most MaxBody bytes):
//
//	X-Finance-Timestamp: <unix seconds when the phone sent it>
//	X-Finance-Signature: hex(HMAC-SHA256(key, "POST\n/v1/events\n" + timestamp + "\n" + body))
//
// The timestamp must be within MaxSkew of the Pi's clock, so a captured request cannot be replayed
// later. Responses: 201 {"id":N} for a new event, 200 {"id":N,"duplicate":true} when an event with the
// same fingerprint is already stored (a retry), 400 for a bad body, 401 for a bad or stale signature.
// The phone keeps an event queued until it gets a 2xx.
package ingest

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"

	"finance/internal/httpx"
	"finance/internal/transaction"
	"finance/internal/wallet"
)

const (
	// MaxBody caps a request body; a notification is well under 1 KiB.
	MaxBody = 16 << 10
	// MaxSkew is how far the phone's timestamp may be from the Pi's clock.
	MaxSkew = 5 * time.Minute
	// MinKeyLen is the shortest HMAC key accepted.
	MinKeyLen = 32

	maxField = 4 << 10 // per text field
)

var fingerprintRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Handler serves the ingest API.
type Handler struct {
	db  *sql.DB
	key []byte
	now func() time.Time
}

// New returns the handler. key is the shared HMAC key, also held in the phone's Keystore.
func New(db *sql.DB, key []byte) (*Handler, error) {
	if len(key) < MinKeyLen {
		return nil, fmt.Errorf("HMAC key is %d bytes, want at least %d", len(key), MinKeyLen)
	}
	return &Handler{db: db, key: key, now: time.Now}, nil
}

// Routes returns the mux: the events endpoint and a health check.
func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", httpx.Health)
	mux.HandleFunc("POST /v1/events", h.postEvent)
	return mux
}

func (h *Handler) postEvent(w http.ResponseWriter, r *http.Request) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		http.Error(w, "content type must be application/json", http.StatusUnsupportedMediaType)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBody))
	if err != nil {
		http.Error(w, "body too large or unreadable", http.StatusRequestEntityTooLarge)
		return
	}
	if reason := h.verify(r, body); reason != "" {
		slog.Warn("rejected event", "reason", reason)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	e, err := decode(body, h.now())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	id, dup, err := store(r.Context(), h.db, e.Fingerprint, body)
	if err != nil {
		slog.Error("store event", "err", err)
		http.Error(w, "could not store event", http.StatusServiceUnavailable)
		return
	}
	slog.Info("event stored", "id", id, "duplicate", dup)
	w.Header().Set("Content-Type", "application/json")
	if dup {
		_, _ = fmt.Fprintf(w, `{"id":%d,"duplicate":true}`, id)
		return
	}
	w.WriteHeader(http.StatusCreated)
	_, _ = fmt.Fprintf(w, `{"id":%d}`, id)
}

// verify checks the timestamp and signature headers. It returns why the request is rejected, or "".
func (h *Handler) verify(r *http.Request, body []byte) string {
	ts := r.Header.Get("X-Finance-Timestamp")
	secs, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return "missing or malformed timestamp"
	}
	if skew := h.now().Sub(time.Unix(secs, 0)); skew > MaxSkew || skew < -MaxSkew {
		return "timestamp outside allowed skew"
	}
	got, err := hex.DecodeString(r.Header.Get("X-Finance-Signature"))
	if err != nil || len(got) != sha256.Size {
		return "missing or malformed signature"
	}
	if !hmac.Equal(got, Sign(h.key, r.Method, r.URL.Path, ts, body)) {
		return "bad signature"
	}
	return ""
}

// Sign computes the request signature. The phone computes the same; tests use it to build requests.
func Sign(key []byte, method, path, timestamp string, body []byte) []byte {
	m := hmac.New(sha256.New, key)
	fmt.Fprintf(m, "%s\n%s\n%s\n", method, path, timestamp)
	m.Write(body)
	return m.Sum(nil)
}

// decode validates the body strictly: one JSON object, known fields only, sane sizes. Whether it is
// a payment is the parser's call; this only keeps junk out of the database.
func decode(body []byte, now time.Time) (wallet.Event, error) {
	if !utf8.Valid(body) {
		return wallet.Event{}, errors.New("body is not valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var e wallet.Event
	if err := dec.Decode(&e); err != nil {
		return wallet.Event{}, fmt.Errorf("body: %v", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return wallet.Event{}, errors.New("body has data after the event")
	}
	switch {
	case !fingerprintRE.MatchString(e.Fingerprint):
		return wallet.Event{}, errors.New("fingerprint must be 64 lowercase hex characters")
	case e.Package == "" || len(e.Package) > 255:
		return wallet.Event{}, errors.New("package_name must be 1 to 255 bytes")
	case e.PostedAt.IsZero() || e.PostedAt.After(now.Add(time.Hour)):
		return wallet.Event{}, errors.New("posted_at missing or in the future")
	}
	for name, v := range map[string]string{"channel_id": e.ChannelID, "title": e.Title, "text": e.Text, "big_text": e.BigText, "sub_text": e.SubText} {
		if len(v) > maxField {
			return wallet.Event{}, fmt.Errorf("%s longer than %d bytes", name, maxField)
		}
	}
	return e, nil
}

// store inserts the event unless its fingerprint is already there, and returns the row id either way.
func store(ctx context.Context, db *sql.DB, eventID string, body []byte) (id int64, duplicate bool, err error) {
	err = db.QueryRowContext(ctx, `INSERT INTO raw_events (event_id, source, payload) VALUES (?, ?, ?)
		ON CONFLICT (event_id) DO NOTHING RETURNING id`, eventID, string(transaction.SourceWallet), string(body)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = db.QueryRowContext(ctx, `SELECT id FROM raw_events WHERE event_id = ?`, eventID).Scan(&id)
		return id, true, err
	}
	return id, false, err
}
