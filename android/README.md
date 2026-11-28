# Android app: Wallet notification forwarder

Kotlin + Jetpack Compose, package `dev.finance.wallet`, min SDK 29. Open this folder in Android Studio.

## Status: step b, capture and upload

`WalletListenerService` stores Google Wallet notifications, as posted, in a local Room database
(`raw_events`), and `UploadWorker` (WorkManager) sends each one to the Pi's `ingest-api`. An event stays
queued until the Pi accepts it: no network or a stopped Pi means a retry with backoff, a refused event
(4xx other than 401) is kept but not resent. Backups and device transfer are off.

- **Upload card:** client key, setup, queue length, last upload and last error. *Upload now* skips a
  waiting retry. Each captured notification shows *uploaded*, *refused* or *queued*.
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

Run the edge stack first ([edge/README.md](../edge/README.md)). Then, with the phone on USB (from `edge/`):

```bash
DIR=/storage/emulated/0/Android/data/dev.finance.wallet/files
# 1. In the app: Upload to the Pi → Create. The Keystore key is made and phone.csr written.
adb pull $DIR/phone.csr ~/finance-ca/phone/phone.csr
# 2. Sign it with the private CA (openssl checks the request's signature).
scripts/ca.sh csr ~/finance-ca ~/finance-ca/phone/phone.csr ~/finance-ca/phone/phone.crt
# 3. Build setup.json, push it, then delete the PC copy (it holds the HMAC key).
scripts/phone-setup.sh https://localhost:8443/v1/events ~/finance-ca/phone/phone.crt ~/finance-ca/caddy-root.crt > setup.json
adb push setup.json $DIR/setup.json && rm setup.json
# 4. In the app: Import. The app deletes setup.json after reading it.
# On the PC stand-in, the phone reaches the PC's port 8443 as its own localhost:
adb reverse tcp:8443 tcp:8443
```

In Git Bash, prefix the `adb` lines with `MSYS_NO_PATHCONV=1` so `/storage/...` is not rewritten. For the
Pi, use its Tailscale URL and leave out the server CA (its certificate is public); `adb reverse` lasts
only while USB is connected.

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
