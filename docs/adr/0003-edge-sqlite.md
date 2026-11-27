# ADR 0003: SQLite instead of Postgres on the Pi

- Status: accepted
- Date: 2026-11-27
- Supersedes: the edge database in ADR 0001 ("PostgreSQL 18 container")

## Context

After ADR 0002 the Pi's database is only an outbox and a raw-event archive: a few payments a day,
two small tables, one user. The phone already queues events until the Pi accepts them, and DynamoDB
is the source of truth. A Postgres container on a 4 GB Pi with a microSD card adds RAM use, card
writes, a password secret, a network between the services and nightly dumps to look after, for none
of which this data needs a server.

## Decision

- The edge database is one SQLite file, `edge.db`, on the `edge-data` Docker volume. `ingest-api`,
  `parser` and `uploader` each open it with `backend/internal/edgedb`, which applies the embedded
  migrations (`PRAGMA user_version`) inside one immediate transaction, so services starting together
  are safe.
- Driver: `github.com/ncruces/go-sqlite3`, pure Go, so builds stay `CGO_ENABLED=0` on distroless.
  It pulls in 3 more modules where `modernc.org/sqlite` pulls in 9.
- WAL journal (readers never block the writer), `synchronous=FULL` (the Pi has no UPS; an event the
  phone was told is stored must survive a power cut), foreign keys on, `STRICT` tables.
- Times are UTC text in one fixed-width layout (`edgedb.TimeLayout`), so text order is time order.

## Consequences

- No database container, no `pg_password` secret and no `data` network. The parser runs with no
  network at all (`network_mode: none`); before, it shared a network with the database.
- The volume must stay a named Docker volume on a local filesystem: a Windows bind mount or a network
  filesystem breaks WAL locking. On the Pi, Docker's data directory must be on the encrypted partition.
- Backups become a consistent snapshot (`VACUUM INTO`) of one file, encrypted and copied to S3,
  instead of `pg_dump`.
- Only one process writes at a time. At a few events a day, waiting on the busy timeout is the worst
  case.
- Removed: the `postgres` service, `backend/migrations` (now `backend/internal/edgedb/migrations`).
