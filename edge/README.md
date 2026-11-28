# Edge stack

The Pi's services in Docker Compose: `caddy` (mTLS on port 8443) → `ingest-api` (checks the HMAC,
stores raw events) → `parser` (raw events → transactions, no network) → `uploader` (to AWS, phase 4).
They share one SQLite file on the `edge-data` volume ([ADR 0003](../docs/adr/0003-edge-sqlite.md)).

## Run it on your PC (stand-in for the Pi)

Needs Docker Desktop running and Git Bash. From this folder:

```bash
# 1. Private CA for client certificates. Keep the CA folder outside the repo; only ca.crt is copied here.
scripts/ca.sh init ~/finance-ca
cp ~/finance-ca/ca.crt secrets/client-ca.crt

# 2. HMAC key the sender signs with (the phone will hold the same key).
openssl rand -base64 32 > secrets/ingest_hmac_key.txt

# 3. A client certificate for the dev sender (the phone gets its own later, from a CSR: ca.sh csr).
scripts/ca.sh client ~/finance-ca dev-sender ~/finance-ca/clients

# 4. Settings: the PC's LAN IP (ipconfig), the address the phone will use. Caddy issues a certificate
#    for it from its own CA and listens on that address only.
printf 'EDGE_HOSTNAME=192.168.0.25\nEDGE_BIND_IP=192.168.0.25\n' > .env

# 5. Start. Until AWS IoT is set up (no iot-device.crt/.key in secrets/), the dev override runs the
#    uploader without them; it idles. With them and IOT_ENDPOINT/IOT_TOPIC in .env, use compose.yaml
#    alone: docker compose up -d --build
docker compose -f compose.yaml -f compose.dev.yaml up -d --build

# 6. Caddy's root certificate: the test client trusts it, and the phone pins it through setup.json.
docker compose cp caddy:/data/caddy/pki/authorities/local/root.crt ~/finance-ca/caddy-root.crt

# 7. Send a test payment, then watch the parser pick it up (within 5 s).
(cd ../backend && go run ./cmd/edge-send -url https://192.168.0.25:8443/v1/events -ca ~/finance-ca/caddy-root.crt \
  -cert ~/finance-ca/clients/dev-sender.crt -key ~/finance-ca/clients/dev-sender.key \
  -hmac-key ../edge/secrets/ingest_hmac_key.txt)
docker compose logs parser
```

Without `-cert`, Caddy refuses the TLS handshake; with a wrong HMAC key, `ingest-api` answers 401.

To look inside the database (dev only; the images have no shell). In Git Bash, `MSYS_NO_PATHCONV=1`
stops it rewriting `/data` into a Windows path:

```bash
MSYS_NO_PATHCONV=1 docker run --rm -v finance-edge_edge-data:/data alpine sh -c \
  "apk add -q sqlite && sqlite3 /data/edge.db 'select id, status, error from raw_events; select * from transactions;'"
```

`docker compose down -v` stops everything and deletes the data, including anything not yet uploaded.

Then set up the phone ([android/README.md](../android/README.md)). If the phone cannot connect, Windows
Firewall may be blocking inbound 8443: allow it for Private networks only.

## Uploading to AWS

The uploader publishes to IoT Core with the device certificate (`secrets/iot-device.key` made on the
device, its CSR registered by Terraform, `iot-device.crt` from `terraform output -raw
iot_device_certificate_pem`). `IOT_ENDPOINT` and `IOT_TOPIC` in `.env` come from `terraform output
iot`. Each payment is marked synced once IoT Core accepts it; `cloud-ingest` books it in the ledger.

## On the Pi

`compose.yaml` alone, with `EDGE_HOSTNAME`/`EDGE_BIND_IP` set to the Pi's LAN IP (`.env.example`). Give
the Pi a DHCP reservation so the IP never changes: setup.json and Caddy's certificate both name it.
The phone uploads only on the home Wi-Fi ([ADR 0004](../docs/adr/0004-home-wifi-uploads.md)).
Provisioning is the Ansible `app` role (phase 1).
