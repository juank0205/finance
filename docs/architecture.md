# Architecture

The Pi automates ingestion and nothing else. Everything a person does, from viewing to manual entries,
categories, net worth and fixing failed parses, happens in the cloud dashboard. See
[ADR 0002](adr/0002-cloud-owns-user-data.md).

## Data flow

1. **Phone.** A Google Wallet payment posts a notification. The Android app's `NotificationListenerService`
   captures it, queues it in Room, signs it (HMAC) and POSTs it to the Pi over the home Wi-Fi with a
   client certificate. Away from home it stays queued and goes up within seconds of joining the Wi-Fi
   ([ADR 0004](adr/0004-home-wifi-uploads.md)).
2. **Pi, ingest.** Caddy verifies the client cert (port 8443) and forwards to `ingest-api`, which
   checks the HMAC and stores the payload untouched in `raw_events`.
3. **Pi, parse.** `parser` (no network access) turns pending raw events into `transactions`: kind,
   amount in minor units, currency, merchant, card last 4 and a `dedup_key`. It does not categorize.
   Events it cannot parse are marked `failed`.
4. **Pi to AWS.** `uploader` publishes each unsynced transaction, and each failed raw event, as one
   message to IoT Core's HTTPS endpoint (mTLS with the device X.509 cert, whose policy allows publishing
   to `finance/<thing>/events` only) and marks it synced once IoT Core accepts it.
5. **AWS, ingest.** An IoT rule invokes `cloud-ingest` (Lambda) with each message. A payment is booked on
   the account whose cards include the payment's card, with the category of the latest earlier entry
   at the same merchant, under an id derived from its `dedup_key`, so a re-sent one is stored once. A
   failed raw event becomes a review item. Lambda retries a failure twice, then moves the message to a
   dead-letter queue whose alarm emails the alert address.
6. **AWS, dashboard.** CloudFront serves the React build from a private S3 bucket. The browser signs
   in with Cognito (hosted page, PKCE) and calls `cloud-api` (Lambda) at `/api` on the same domain:
   CloudFront forwards it to the function's URL, signed with Origin Access Control, and the URL
   accepts nothing else. `cloud-api` checks the Cognito access token on every request
   ([deploy-api.md](deploy-api.md)). The API
   covers reading summaries and transactions, manual entries (`POST`/`PUT`/`DELETE /v1/transactions`), recurring rules
   (`/v1/recurring`), categories and net worth.
7. **AWS, recurring.** `cloud-api` creates the occurrences of recurring rules (mortgage, phone bill,
   salary) that are due, as normal transactions with source `recurring`, on the first request of each
   day, so no scheduled job is needed. Each rule remembers the last day it covered and only creates
   later days: editing a rule changes only the future, and a deleted occurrence never comes back. The
   dedup key `recurring:<rule>:<date>` makes a repeated run harmless. Rules are for direct debits and
   transfers; card payments already arrive from the phone.

**Source of truth:** DynamoDB in AWS. The Pi's SQLite file is an outbox and raw-event archive: it buffers
while AWS is unreachable and keeps the original notification text so a fixed parser can re-run. Data
only flows Pi → AWS, never back, so there are no sync conflicts.

## Why these AWS services (cheapest secure tier, aiming for $0 inside the free tier)

| Need | Choice | Instead of |
|---|---|---|
| Compute | Lambda (arm64 container images + Lambda Web Adapter) | Fargate + ALB |
| Database | DynamoDB on-demand (+ Athena on S3 for ad-hoc SQL) | RDS |
| Network | No VPC; IAM-authenticated TLS to AWS APIs | VPC + NAT Gateway |
| Secrets | SSM Parameter Store SecureString | Secrets Manager |
| Edge connectivity | IoT Core (per-device X.509) | Long-lived IAM keys on the Pi |
| Encryption at rest | AWS-owned/AWS-managed keys | Customer-managed KMS keys ($1/month each) |

## Edge networks (edge/compose.yaml)

| Network | Members | Internet |
|---|---|---|
| `public` | caddy | published port 8443 only, bound to the Pi's LAN IP |
| `front` | caddy, ingest-api | no |
| `egress` | uploader | yes (IoT Core) |
| none | parser | no network at all |

`ingest-api`, `parser` and `uploader` reach the database as a file on the shared `edge-data` volume,
not over a network ([ADR 0003](adr/0003-edge-sqlite.md)).
