// Package edgedb opens the Pi's SQLite database and brings its schema up to date. ingest-api, parser
// and uploader share it as one file on a Docker volume, so none of them needs a network to reach it.
package edgedb

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3"
	_ "github.com/ncruces/go-sqlite3/driver" // registers "sqlite3"; pure Go, so builds stay CGO_ENABLED=0
)

//go:embed migrations/*.sql
var migrations embed.FS

// TimeLayout is how every time column is stored: UTC and fixed width, so text order is time order.
const TimeLayout = "2006-01-02T15:04:05.000Z"

// pragmas run on every new connection, after the driver's default one-minute busy timeout (a writer
// waits for another's lock instead of failing). synchronous FULL syncs every commit: the Pi has no UPS,
// and an event the phone was told is stored must survive a power cut.
const pragmas = "_pragma=synchronous(full)&_pragma=foreign_keys(on)"

// Open opens the database at path, creating it if needed, and applies pending migrations. Every service
// calls it at start. Migrations run in one immediate transaction, so services starting together apply
// each one once.
func Open(ctx context.Context, file string) (*sql.DB, error) {
	db, err := sql.Open("sqlite3", "file:"+filepath.ToSlash(file)+"?"+pragmas)
	if err != nil {
		return nil, err
	}
	if err := useWAL(ctx, db); err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", file, err)
	}
	if err := migrate(ctx, db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate %s: %w", file, err)
	}
	return db, nil
}

// useWAL switches the file to write-ahead logging, so the services read while one writes. The mode is
// stored in the file, so this only changes something on first start. Switching needs the database to
// itself and fails at once instead of waiting on the busy timeout, so services starting together retry.
func useWAL(ctx context.Context, db *sql.DB) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		var mode string
		err := db.QueryRowContext(ctx, "PRAGMA journal_mode = wal").Scan(&mode)
		switch {
		case err == nil && mode == "wal":
			return nil
		case err == nil:
			return fmt.Errorf("journal_mode is %s, want wal", mode)
		case !errors.Is(err, sqlite3.BUSY):
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("switch to WAL: %w", err)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// migrate applies migrations/NNNN_*.sql in order. PRAGMA user_version holds the number of the last one
// applied.
func migrate(ctx context.Context, db *sql.DB) error {
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(files)

	tx, err := db.BeginTx(ctx, nil) // the driver begins IMMEDIATE: the write lock is taken up front
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > len(files) {
		return fmt.Errorf("database is at version %d, newer than this binary's %d", version, len(files))
	}
	for i, name := range files {
		n := i + 1
		if !strings.HasPrefix(path.Base(name), fmt.Sprintf("%04d_", n)) {
			return fmt.Errorf("migration %s out of sequence, want number %04d", name, n)
		}
		if n <= version {
			continue
		}
		body, err := migrations.ReadFile(name)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", len(files))); err != nil {
		return err
	}
	return tx.Commit()
}
