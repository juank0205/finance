// Command parser turns raw_events into clean transactions. It runs with no network at all and reaches
// the database as a file on the shared volume, so a malicious upload cannot exfiltrate data.
// Categories are assigned in the cloud, where they are configured.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"finance/internal/edgedb"
	"finance/internal/edgeparse"
)

// interval is how often the parser looks for new events. SQLite has no notifications, and the
// check reads one small index, so polling costs next to nothing.
const interval = 5 * time.Second

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	path := os.Getenv("EDGE_DB_PATH")
	if path == "" {
		slog.Error("EDGE_DB_PATH is not set")
		os.Exit(1)
	}
	db, err := edgedb.Open(ctx, path)
	if err != nil {
		slog.Error("open database", "err", err)
		os.Exit(1)
	}
	defer db.Close()

	slog.Info("parser started", "interval", interval)
	if err := edgeparse.Run(ctx, db, interval); err != nil {
		slog.Error("parser stopped", "err", err)
		os.Exit(1)
	}
	slog.Info("parser stopped")
}
