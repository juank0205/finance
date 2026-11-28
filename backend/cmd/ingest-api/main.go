// Command ingest-api receives raw Google Wallet notification events from the Android app.
// Caddy terminates mTLS in front of it; only requests with a valid client cert reach here, and each
// must also carry a valid HMAC signature (see internal/ingest).
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"os"

	"finance/internal/edgedb"
	"finance/internal/httpx"
	"finance/internal/ingest"
)

func main() {
	if err := run(); err != nil {
		slog.Error("ingest-api stopped", "err", err)
		os.Exit(1)
	}
}

func run() error {
	key, err := readKey(os.Getenv("INGEST_HMAC_KEY_FILE"))
	if err != nil {
		return err
	}
	path := os.Getenv("EDGE_DB_PATH")
	if path == "" {
		return fmt.Errorf("EDGE_DB_PATH is not set")
	}
	db, err := edgedb.Open(context.Background(), path)
	if err != nil {
		return err
	}
	defer db.Close()

	h, err := ingest.New(db, key)
	if err != nil {
		return err
	}
	return httpx.Run(httpx.Addr(), h.Routes())
}

// readKey reads the HMAC key file: base64, as `openssl rand -base64 32` writes it.
func readKey(file string) ([]byte, error) {
	if file == "" {
		return nil, fmt.Errorf("INGEST_HMAC_KEY_FILE is not set")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	key, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(b)))
	if err != nil {
		return nil, fmt.Errorf("%s: not base64: %w", file, err)
	}
	return key, nil
}
