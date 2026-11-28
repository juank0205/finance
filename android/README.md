# Android app: Wallet notification forwarder

Kotlin + Jetpack Compose, package `dev.finance.wallet`, min SDK 29. Open this folder in Android Studio.

## Status: step b, capture and upload

`WalletListenerService` stores Google Wallet notifications, as posted, in a local Room database
(`raw_events`), and `UploadWorker` (WorkManager) sends each one to the Pi's `ingest-api` over the home
Wi-Fi ([ADR 0004](../docs/adr/0004-home-wifi-uploads.md)). An event stays queued until the Pi accepts
it. Uploads run on a new capture, whenever the phone joins a Wi-Fi network, every 15 minutes on Wi-Fi,
and on *Upload now*; away from home the attempt finds no Pi and waits for the next one, without backoff.
A refused event (4xx other than 401) is kept but not resent. Backups and device transfer are off.

- **Upload card:** client key, setup, queue length, last upload and last error. Each captured
  notification shows *uploaded*, *refused* or *queued*.
- **Trust:** the only server certificate accepted is one from Caddy's own CA (`server_ca` in
  setup.json), so on any other network the handshake fails before anything is sent.
- **Secrets:** the TLS client key is generated in the Android Keystore and never leaves it; the HMAC key
  is imported into the Keystore from setup.json. The ingest URL and certificates sit in no-backup storage.
- **HTTP:** the platform's `HttpsURLConnection` (no HTTP library). Wire format, signature and outcomes:
  `upload/Wire.kt`, matching `backend/internal/ingest`.

- **Setup screen:** grant notification access. Turning off battery optimization is optional: Android
  keeps a notification listener running on its own, so do it only if payments go missing. On Samsung,
  the setting that matters is Battery → Background usage limits → *Never auto sleeping apps*.
- **Apps seen:** package names (never content) of every app that posted since the listener started.
  Use it on the real phone to confirm Wallet's package is `com.google.android.apps.walletnfcrel`.
- **Duplicates:** the same notification seen twice is stored once (`fingerprint`). A re-post with a new
  time is a new row; the Pi's `dedup_key` decides whether it is the same payment.

### Testing on the emulator

Debug builds also capture notifications posted from adb (release builds keep Wallet only):

```bash
adb shell cmd notification allow_listener dev.finance.wallet/dev.finance.wallet.capture.WalletListenerService
adb shell "cmd notification post -t 'Carrefour' test1 'EUR 12.50 with Visa 0392'"
```

Real Wallet payments need the real phone (the emulator has no NFC). On Android 13+, a sideloaded app may
show notification access as a "restricted setting": App info → ⋮ → *Allow restricted settings*.

### Checks

```bash
./gradlew :app:testDebugUnitTest :app:lintDebug :app:assembleRelease
```

### Connecting to the Pi (or the PC stand-in)

Run the edge stack first ([edge/README.md](../edge/README.md)). Then, with the phone on USB for adb and on
the home Wi-Fi (from `edge/`, with the Pi's or the PC's LAN IP):

```bash
DIR=/storage/emulated/0/Android/data/dev.finance.wallet/files
# 1. In the app: Upload to the Pi → Create. The Keystore key is made and phone.csr written.
adb pull $DIR/phone.csr ~/finance-ca/phone/phone.csr
# 2. Sign it with the private CA (openssl checks the request's signature).
scripts/ca.sh csr ~/finance-ca ~/finance-ca/phone/phone.csr ~/finance-ca/phone/phone.crt
# 3. Build setup.json, push it, then delete the PC copy (it holds the HMAC key).
scripts/phone-setup.sh https://192.168.0.25:8443/v1/events ~/finance-ca/phone/phone.crt ~/finance-ca/caddy-root.crt > setup.json
adb push setup.json $DIR/setup.json && rm setup.json
# 4. In the app: Import. The app deletes setup.json after reading it.
```

In Git Bash, prefix the `adb` lines with `MSYS_NO_PATHCONV=1` so `/storage/...` is not rewritten. Moving
from the PC to the Pi needs only a new setup.json (the Pi's IP and its Caddy root); the phone's key and
certificate stay.

## Still to come

| Component | Job |
|---|---|
| Heartbeat | Periodic ping so the Pi can alert when the phone goes silent |
| Certificate renewal | The client certificate lasts 2 years; the app should warn before it expires |

## Rules

- Forward raw notification text only; parsing happens on the Pi so parser fixes never need an app update.
- No analytics or crash SDKs; the app sees financial data.
- Exclude the app from battery optimization or Android will kill the listener.
- Disable backups of app data (`android:allowBackup="false"`), so the keys and queue never leave the phone.
