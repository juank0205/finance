# ADR 0004: The phone uploads over the home Wi-Fi only

- Status: accepted
- Date: 2026-11-28
- Supersedes: Tailscale between the phone and the Pi (ADR 0001, architecture)

## Context

The phone app queues every captured payment and sends it to the Pi's `ingest-api`. The first design put
both on a Tailscale network, so uploads would work from anywhere. The owner wants no VPN on the phone:
payments may wait until the phone is back on the home Wi-Fi.

## Decision

- The Pi has a fixed LAN IP (DHCP reservation) and Caddy listens on that IP only, port 8443. Nothing is
  forwarded from the router.
- Caddy issues the server certificate from its own CA (`tls internal`); no public CA can certify a LAN
  address. The phone pins that CA (`server_ca` in setup.json) and trusts no other server certificate.
- "Home" is not detected by Wi-Fi name, which would need location permission: the app simply tries on
  Wi-Fi, and away from home the Pi is not there. The pinned certificate makes this safe: on any other
  network the TLS handshake fails before the client certificate or any event is sent.
- Uploads run on a new capture, when the phone joins a Wi-Fi network (a `NetworkCallback`, kept alive by
  the notification listener's process), every 15 minutes while on Wi-Fi, and on *Upload now*. A failed
  attempt is not retried with backoff, which could hold the queue for hours after coming home.
- The worker sends through the Wi-Fi network that met its constraint, so a Wi-Fi without internet,
  where Android keeps mobile data as the default network, still reaches the Pi.
- Caddy: `default_sni` set to the LAN IP (clients connecting by IP send no SNI, and inside Docker the
  connection's local address is the container's) and `strict_sni_host insecure_off` (the check only
  matters with several sites; there is one).

## Consequences

- No VPN on the phone and no Tailscale account. Payments reach the Pi seconds after coming home, not
  seconds after paying; the dashboard lags by the time away.
- Port 8443 is reachable from every device on the home Wi-Fi. mTLS with the private CA and the HMAC
  signature keep them out; the firewall allows the home subnet only.
- Moving from the PC stand-in to the Pi needs only a new setup.json; the phone's key and certificate
  stay.
- The Ansible `tailscale` role leaves `site.yml`; it stays as an option for SSH from outside home.
