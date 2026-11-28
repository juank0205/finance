#!/usr/bin/env bash
# Builds the phone's setup.json (see android/.../upload/Setup.kt) on stdout:
#
#   phone-setup.sh <url> <client-cert> [server-ca] > setup.json
#
# <url>          https://localhost:8443/v1/events on the PC (with `adb reverse tcp:8443 tcp:8443`),
#                https://<pi>.<tailnet>.ts.net:8443/v1/events on the Pi
# <client-cert>  the phone's certificate, from `ca.sh csr`
# [server-ca]    Caddy's local root on the PC; leave out for the Pi (its certificate is public)
#
# setup.json holds the HMAC key: push it straight to the phone, import it, and delete the PC copy.
set -euo pipefail

[ $# -ge 2 ] && [ $# -le 3 ] || { sed -n '2,11p' "$0" >&2; exit 2; }
url=$1 cert=$2 ca=${3:-}
key_file="$(dirname "$0")/../secrets/ingest_hmac_key.txt"

# PEM is base64, dashes and spaces: only the line breaks need escaping for JSON.
json_pem() { awk 'BEGIN { ORS = "" } { print $0 "\\n" }' "$1"; }

printf '{"url":"%s","hmac_key":"%s","client_cert":"%s","server_ca":"%s"}\n' \
  "$url" "$(tr -d '\r\n' <"$key_file")" "$(json_pem "$cert")" "$( [ -n "$ca" ] && json_pem "$ca")"
