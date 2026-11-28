// Command edge-send posts one test notification event to ingest-api the way the phone will: through
// Caddy's mTLS with a client certificate, signed with the HMAC key. A development tool; it is never
// deployed.
//
//	go run ./cmd/edge-send -url https://192.168.0.25:8443/v1/events -ca caddy-root.crt \
//	  -cert dev-sender.crt -key dev-sender.key \
//	  -hmac-key ../edge/secrets/ingest_hmac_key.txt -title "LE DJANGO" -text "€30.25 with Revolut Mastercard ••8621"
package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"finance/internal/ingest"
	"finance/internal/wallet"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "edge-send:", err)
		os.Exit(1)
	}
}

func run() error {
	target := flag.String("url", "", "ingest endpoint, https://<LAN IP>:8443/v1/events")
	caFile := flag.String("ca", "", "CA that signed the server certificate (Caddy's local root on the PC)")
	certFile := flag.String("cert", "", "client certificate")
	keyFile := flag.String("key", "", "client private key")
	hmacFile := flag.String("hmac-key", "", "HMAC key file (base64)")
	pkg := flag.String("package", wallet.Package, "package_name")
	title := flag.String("title", "LE DJANGO", "notification title")
	text := flag.String("text", "€30.25 with Revolut Mastercard ••8621", "notification text")
	flag.Parse()
	if *target == "" {
		return fmt.Errorf("-url is required")
	}

	tlsConf := &tls.Config{MinVersion: tls.VersionTLS12}
	if *certFile != "" {
		cert, err := tls.LoadX509KeyPair(*certFile, *keyFile)
		if err != nil {
			return err
		}
		tlsConf.Certificates = []tls.Certificate{cert}
	}
	if *caFile != "" {
		pem, err := os.ReadFile(*caFile)
		if err != nil {
			return err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return fmt.Errorf("%s: no certificates", *caFile)
		}
		tlsConf.RootCAs = pool
	}
	key, err := readKey(*hmacFile)
	if err != nil {
		return err
	}

	posted := time.Now().UTC()
	e := wallet.Event{
		Package:   *pkg,
		ChannelID: "tapandpay.transactions.low",
		PostedAt:  posted,
		Title:     *title,
		Text:      *text,
	}
	e.Fingerprint = fingerprint(e.Package, strconv.FormatInt(posted.UnixMilli(), 10), e.Title, e.Text)
	body, err := json.Marshal(e)
	if err != nil {
		return err
	}

	u, err := url.Parse(*target)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Finance-Timestamp", ts)
	req.Header.Set("X-Finance-Signature", hex.EncodeToString(ingest.Sign(key, http.MethodPost, u.Path, ts, body)))

	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: tlsConf}}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	fmt.Printf("%s %s\n", resp.Status, bytes.TrimSpace(out))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("not accepted")
	}
	return nil
}

// fingerprint matches the Android app's: SHA-256 of the parts, each prefixed by its byte length.
func fingerprint(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func readKey(file string) ([]byte, error) {
	if file == "" {
		return nil, fmt.Errorf("-hmac-key is required")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(string(bytes.TrimSpace(b)))
}
