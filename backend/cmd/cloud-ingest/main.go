// Command cloud-ingest books what the Pi uploads. The IoT Core rule invokes it with one
// internal/outbox message per event; see internal/cloudingest.
//
// Unlike cloud-api it is not an HTTP server behind Lambda Web Adapter: the event is not an HTTP
// request, and with the plain Lambda runtime (aws-lambda-go) a returned error is a failed invocation,
// which is what makes Lambda retry it and then move it to the dead-letter queue.
package main

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"os"
	"time"
	_ "time/tzdata" // the distroless image has no zoneinfo of its own

	"github.com/aws/aws-lambda-go/lambda"

	"finance/internal/cloudingest"
	"finance/internal/fx"
	"finance/internal/ledger"
	"finance/internal/ledger/dynamostore"
	"finance/internal/outbox"
)

func main() {
	svc, err := service(context.Background())
	if err != nil {
		slog.Error("cloud-ingest cannot start", "err", err)
		os.Exit(1)
	}
	lambda.Start(func(ctx context.Context, m outbox.Message) error {
		return cloudingest.Handle(ctx, svc, m)
	})
}

// service builds the ledger the same way cloud-api does, on the same table.
func service(ctx context.Context) (*ledger.Service, error) {
	table := os.Getenv("FINANCE_TABLE")
	if table == "" {
		return nil, errors.New("FINANCE_TABLE is not set")
	}
	loc, err := time.LoadLocation(cmp.Or(os.Getenv("FINANCE_TZ"), "Europe/Paris"))
	if err != nil {
		return nil, err
	}
	db, err := dynamostore.Connect(ctx, os.Getenv("FINANCE_DYNAMODB_ENDPOINT"))
	if err != nil {
		return nil, err
	}
	store := dynamostore.New(db, table)
	return ledger.NewService(store, loc, cmp.Or(os.Getenv("FINANCE_CURRENCY"), "EUR"), fx.New()), nil
}
