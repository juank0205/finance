package ingest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"finance/internal/edgedb"
	"finance/internal/edgeparse"
)

var (
	key   = []byte("0123456789abcdef0123456789abcdef")
	clock = time.Date(2026, 11, 27, 13, 8, 30, 0, time.UTC)
)

// body is the second real notification from the phone, as the app will send it.
const body = `{"fingerprint":"5f0c6c1e4b7a2d9e8f3a1b0c9d8e7f6a5b4c3d2e1f0a9b8c7d6e5f4a3b2c1d0e",` +
	`"package_name":"com.google.android.apps.walletnfcrel","channel_id":"tapandpay.transactions.low",` +
	`"posted_at":"2026-11-27T13:08:16.000Z","title":"LE DJANGO","text":"€30.25 with Revolut Mastercard ••8621",` +
	`"big_text":"","sub_text":""}`

func setup(t *testing.T) (*sql.DB, http.Handler) {
	t.Helper()
	db, err := edgedb.Open(context.Background(), filepath.Join(t.TempDir(), "edge.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	h, err := New(db, key)
	if err != nil {
		t.Fatal(err)
	}
	h.now = func() time.Time { return clock }
	return db, h.Routes()
}

type req struct {
	body        string
	at          time.Time
	key         []byte
	path        string // signed path; defaults to /v1/events
	contentType string
	noSignature bool
}

func send(t *testing.T, h http.Handler, q req) *httptest.ResponseRecorder {
	t.Helper()
	if q.at.IsZero() {
		q.at = clock
	}
	if q.key == nil {
		q.key = key
	}
	if q.path == "" {
		q.path = "/v1/events"
	}
	if q.contentType == "" {
		q.contentType = "application/json"
	}
	r := httptest.NewRequest(http.MethodPost, "/v1/events", strings.NewReader(q.body))
	r.Header.Set("Content-Type", q.contentType)
	if !q.noSignature {
		ts := strconv.FormatInt(q.at.Unix(), 10)
		r.Header.Set("X-Finance-Timestamp", ts)
		r.Header.Set("X-Finance-Signature", hex.EncodeToString(Sign(q.key, http.MethodPost, q.path, ts, []byte(q.body))))
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestStoresEventOnceAndParserReadsIt(t *testing.T) {
	db, h := setup(t)

	w := send(t, h, req{body: body})
	if w.Code != http.StatusCreated || w.Body.String() != `{"id":1}` {
		t.Fatalf("first post = %d %s", w.Code, w.Body)
	}
	// The phone retries (no answer reached it): new timestamp, same event.
	w = send(t, h, req{body: body, at: clock.Add(time.Minute)})
	if w.Code != http.StatusOK || w.Body.String() != `{"id":1,"duplicate":true}` {
		t.Fatalf("retry = %d %s", w.Code, w.Body)
	}

	var n int
	var payload, status, eventID string
	if err := db.QueryRow(`SELECT count(*), payload, status, event_id FROM raw_events`).Scan(&n, &payload, &status, &eventID); err != nil {
		t.Fatal(err)
	}
	if n != 1 || payload != body || status != "pending" || !strings.HasPrefix(eventID, "5f0c6c1e") {
		t.Errorf("stored %d rows, payload=%q status=%s event_id=%s", n, payload, status, eventID)
	}

	r, err := edgeparse.Pass(context.Background(), db)
	if err != nil || r.Parsed != 1 {
		t.Fatalf("parser pass = %+v, %v", r, err)
	}
	var merchant string
	var amount int64
	if err := db.QueryRow(`SELECT merchant, amount_minor FROM transactions`).Scan(&merchant, &amount); err != nil {
		t.Fatal(err)
	}
	if merchant != "LE DJANGO" || amount != -3025 {
		t.Errorf("transaction = %s %d", merchant, amount)
	}
}

func TestRejectsUnsignedOrStaleRequests(t *testing.T) {
	db, h := setup(t)
	tests := map[string]req{
		"no signature":     {body: body, noSignature: true},
		"wrong key":        {body: body, key: []byte("another key that is long enough!!")},
		"signed for other": {body: body, path: "/v1/other"},
		"too old":          {body: body, at: clock.Add(-MaxSkew - time.Second)},
		"from the future":  {body: body, at: clock.Add(MaxSkew + time.Second)},
	}
	for name, q := range tests {
		if w := send(t, h, q); w.Code != http.StatusUnauthorized {
			t.Errorf("%s: status %d, want 401", name, w.Code)
		}
	}

	// A body changed after signing.
	ts := strconv.FormatInt(clock.Unix(), 10)
	r := httptest.NewRequest(http.MethodPost, "/v1/events", strings.NewReader(strings.Replace(body, "30.25", "3.25", 1)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Finance-Timestamp", ts)
	r.Header.Set("X-Finance-Signature", hex.EncodeToString(Sign(key, http.MethodPost, "/v1/events", ts, []byte(body))))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("tampered body: status %d, want 401", w.Code)
	}

	var n int
	if err := db.QueryRow(`SELECT count(*) FROM raw_events`).Scan(&n); err != nil || n != 0 {
		t.Errorf("stored %d rows (%v), want none", n, err)
	}
}

func TestRejectsBadBodies(t *testing.T) {
	_, h := setup(t)
	tests := map[string]struct {
		q    req
		want int
	}{
		"wrong content type": {req{body: body, contentType: "text/plain"}, http.StatusUnsupportedMediaType},
		"too large":          {req{body: `{"title":"` + strings.Repeat("x", MaxBody) + `"}`}, http.StatusRequestEntityTooLarge},
		"not JSON":           {req{body: "hello"}, http.StatusBadRequest},
		"unknown field":      {req{body: strings.Replace(body, `"title"`, `"amount":1,"title"`, 1)}, http.StatusBadRequest},
		"trailing data":      {req{body: body + `{}`}, http.StatusBadRequest},
		"bad fingerprint":    {req{body: strings.Replace(body, "5f0c6c1e", "5F0C6C1E", 1)}, http.StatusBadRequest},
		"no package":         {req{body: strings.Replace(body, "com.google.android.apps.walletnfcrel", "", 1)}, http.StatusBadRequest},
		"posted in future":   {req{body: strings.Replace(body, "2026-11-27T13:08:16", "2026-11-28T13:08:16", 1)}, http.StatusBadRequest},
		"invalid UTF-8":      {req{body: strings.Replace(body, "LE DJANGO", "LE \xff", 1)}, http.StatusBadRequest},
		"field too long":     {req{body: strings.Replace(body, `"big_text":""`, `"big_text":"`+strings.Repeat("x", maxField+1)+`"`, 1)}, http.StatusBadRequest},
	}
	for name, tt := range tests {
		if w := send(t, h, tt.q); w.Code != tt.want {
			t.Errorf("%s: status %d, want %d (%s)", name, w.Code, tt.want, bytes.TrimSpace(w.Body.Bytes()))
		}
	}
}

func TestNewRejectsShortKey(t *testing.T) {
	if _, err := New(nil, []byte("short")); err == nil {
		t.Error("short key accepted")
	}
}
