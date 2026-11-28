#!/usr/bin/env bash
# Private CA for the phone's client certificate (mTLS to Caddy on port 8443).
#
#   ca.sh init   <ca-dir>                     create the CA key and certificate
#   ca.sh client <ca-dir> <name> <out-dir>    issue a client key + certificate (dev sender, tests)
#   ca.sh csr    <ca-dir> <csr-file> <out>    sign a CSR whose key never leaves its device (the phone)
#
# Keep <ca-dir> OFF the Pi and out of the repo (e.g. an encrypted USB stick): whoever has ca.key can
# mint certificates Caddy accepts. Only ca.crt goes to the Pi, as edge/secrets/client-ca.crt.
set -euo pipefail
export MSYS_NO_PATHCONV=1 # Git Bash on Windows would rewrite "/CN=..." into a path

CA_DAYS=3650
CLIENT_DAYS=730

usage() { sed -n '2,10p' "$0" >&2; exit 2; }

# With path conversion off, Windows' openssl cannot open Git Bash paths like /c/Users/...; hand it C:/Users/...
native() { if command -v cygpath >/dev/null; then cygpath -m "$1"; else printf '%s\n' "$1"; fi; }

client_ext() {
  printf '%s\n' \
    'basicConstraints = critical, CA:false' \
    'keyUsage = critical, digitalSignature' \
    'extendedKeyUsage = clientAuth'
}

sign() { # <ca-dir> <csr> <out-crt>
  # A file next to the output, not <(...) or mktemp: Windows' openssl cannot read /dev/fd or /tmp.
  local ext="$3.ext"
  client_ext >"$ext"
  openssl x509 -req -in "$2" -CA "$1/ca.crt" -CAkey "$1/ca.key" -CAcreateserial \
    -days "$CLIENT_DAYS" -sha256 -extfile "$ext" -out "$3"
  rm -f "$ext"
  openssl x509 -in "$3" -noout -subject -enddate
}

cmd=${1:-}
case "$cmd" in
  init)
    [ $# -eq 2 ] || usage
    dir=$(native "$2")
    [ ! -e "$dir/ca.key" ] || { echo "$dir/ca.key exists; refusing to overwrite" >&2; exit 1; }
    mkdir -p "$dir" && chmod 700 "$dir"
    (umask 077 && openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$dir/ca.key")
    openssl req -x509 -new -key "$dir/ca.key" -sha256 -days "$CA_DAYS" -subj "/CN=finance phone CA" \
      -addext "basicConstraints = critical, CA:true, pathlen:0" \
      -addext "keyUsage = critical, keyCertSign, cRLSign" \
      -out "$dir/ca.crt"
    echo "CA ready. Copy $dir/ca.crt to edge/secrets/client-ca.crt; keep ca.key offline."
    ;;
  client)
    [ $# -eq 4 ] || usage
    dir=$(native "$2") name=$3 out=$(native "$4")
    mkdir -p "$out"
    (umask 077 && openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$out/$name.key")
    openssl req -new -key "$out/$name.key" -subj "/CN=$name" -out "$out/$name.csr"
    sign "$dir" "$out/$name.csr" "$out/$name.crt"
    rm "$out/$name.csr"
    ;;
  csr)
    [ $# -eq 4 ] || usage
    sign "$(native "$2")" "$(native "$3")" "$(native "$4")"
    ;;
  *) usage ;;
esac
