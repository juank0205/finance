// Command uploader publishes the Pi's outbox (parsed transactions and failed raw events) to AWS IoT
// Core over HTTPS with the device's X.509 certificate. It is the only edge service allowed to reach the
// internet, and its IoT policy lets it publish to one topic only.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"finance/internal/edgedb"
	"finance/internal/uploader"
)

// interval is how often the outbox is checked. Payments reach the Pi a few at a time, so there is
// nothing to gain from going faster.
const interval = 30 * time.Second

func main() {
	if err := run(); err != nil {
		slog.Error("uploader stopped", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	endpoint, topic := os.Getenv("IOT_ENDPOINT"), os.Getenv("IOT_TOPIC")
	if endpoint == "" {
		// Until the IoT module is applied there is nowhere to upload to; idle instead of crash-looping.
		slog.Warn("IOT_ENDPOINT is not set; not uploading")
		<-ctx.Done()
		return nil
	}
	cert, err := tls.LoadX509KeyPair(os.Getenv("IOT_CERT_FILE"), os.Getenv("IOT_KEY_FILE"))
	if err != nil {
		return err
	}
	pub, err := uploader.NewIoTPublisher(endpoint, topic, cert)
	if err != nil {
		return err
	}
	path := os.Getenv("EDGE_DB_PATH")
	if path == "" {
		return errors.New("EDGE_DB_PATH is not set")
	}
	db, err := edgedb.Open(ctx, path)
	if err != nil {
		return err
	}
	defer db.Close()

	slog.Info("uploader started", "endpoint", endpoint, "topic", topic, "interval", interval)
	return uploader.Run(ctx, db, pub, interval)
}
