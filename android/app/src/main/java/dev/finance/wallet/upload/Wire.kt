package dev.finance.wallet.upload

import dev.finance.wallet.capture.RawEvent
import org.json.JSONObject
import java.time.Instant
import javax.crypto.Mac

/**
 * The ingest protocol, as `backend/internal/ingest` specifies it. The Pi rejects unknown fields, so
 * the body carries exactly these.
 */
fun RawEvent.toIngestJson(): String = JSONObject()
    .put("fingerprint", fingerprint)
    .put("package_name", packageName)
    .put("channel_id", channelId)
    .put("posted_at", Instant.ofEpochMilli(postedAt).toString()) // RFC 3339, UTC
    .put("title", title)
    .put("text", text)
    .put("big_text", bigText)
    .put("sub_text", subText)
    .toString()

/** Hex HMAC-SHA256 over method, path, timestamp and body; `mac` is initialised with the shared key. */
fun requestSignature(mac: Mac, method: String, path: String, timestamp: String, body: ByteArray): String {
    mac.update("$method\n$path\n$timestamp\n".toByteArray(Charsets.UTF_8))
    mac.update(body)
    return mac.doFinal().joinToString("") { "%02x".format(it) }
}

/** What to do with an event after the Pi answered. */
sealed interface Outcome {
    /** Stored, now or before (a retry of an event the Pi already has). */
    data object Accepted : Outcome

    /** The Pi will never take this event; keep it on the phone but stop sending it. */
    data class Rejected(val reason: String) : Outcome

    /** Try again later: no network, the Pi is down, or a 401 (wrong key, or the clocks disagree). */
    data class Retry(val reason: String) : Outcome
}

fun outcomeOf(status: Int, message: String): Outcome = when (status) {
    200, 201 -> Outcome.Accepted
    400, 413, 415 -> Outcome.Rejected("HTTP $status: $message".take(300))
    else -> Outcome.Retry("HTTP $status: $message".take(300))
}
