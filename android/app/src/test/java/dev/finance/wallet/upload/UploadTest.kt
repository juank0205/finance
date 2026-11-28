package dev.finance.wallet.upload

import dev.finance.wallet.capture.RawEvent
import dev.finance.wallet.capture.WALLET_PACKAGE
import org.json.JSONObject
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.security.KeyPairGenerator
import java.security.Signature
import java.security.spec.ECGenParameterSpec
import javax.crypto.Mac
import javax.crypto.spec.SecretKeySpec

class UploadTest {
    @Test
    fun signatureMatchesTheServer() {
        // Computed with backend/internal/ingest.Sign for the same inputs.
        val mac = Mac.getInstance("HmacSHA256").apply {
            init(SecretKeySpec("0123456789abcdef0123456789abcdef".toByteArray(), "HmacSHA256"))
        }
        val body = """{"fingerprint":"ab","title":"LE DJANGO","text":"€30.25 with Revolut Mastercard ••8621"}"""
        assertEquals(
            "a3a27fd60e4105d0a9f249098bf0077fe67af77cdbf3b08d4e003e5a0e9a0d81",
            requestSignature(mac, "POST", "/v1/events", "1795821947", body.toByteArray()),
        )
    }

    @Test
    fun jsonHasExactlyTheProtocolFields() {
        val event = RawEvent.of(
            WALLET_PACKAGE, "0|key", "tapandpay.transactions.low", 1_795_820_896_512,
            "LE DJANGO", "€30.25 with Revolut Mastercard ••8621", "", "", 1_795_820_897_000,
        )
        val json = JSONObject(event.toIngestJson())
        assertEquals(
            setOf("fingerprint", "package_name", "channel_id", "posted_at", "title", "text", "big_text", "sub_text"),
            json.keys().asSequence().toSet(),
        )
        assertEquals(event.fingerprint, json.getString("fingerprint"))
        assertEquals("2026-11-27T23:08:16.512Z", json.getString("posted_at"))
        assertEquals("€30.25 with Revolut Mastercard ••8621", json.getString("text"))
    }

    @Test
    fun outcomes() {
        assertEquals(Outcome.Accepted, outcomeOf(201, ""))
        assertEquals(Outcome.Accepted, outcomeOf(200, """{"id":1,"duplicate":true}"""))
        assertTrue(outcomeOf(400, "bad") is Outcome.Rejected)
        assertTrue(outcomeOf(401, "unauthorized") is Outcome.Retry)
        assertTrue(outcomeOf(503, "") is Outcome.Retry)
    }

    @Test
    fun csrIsSignedByTheKey() {
        val keys = KeyPairGenerator.getInstance("EC").apply { initialize(ECGenParameterSpec("secp256r1")) }.generateKeyPair()
        val signer = { data: ByteArray ->
            Signature.getInstance("SHA256withECDSA").run { initSign(keys.private); update(data); sign() }
        }
        val csr = certificationRequest("finance-phone", keys.public.encoded, signer)

        // SEQUENCE { info SEQUENCE, algorithm SEQUENCE, BIT STRING }: take the parts apart again.
        val (outer, _) = read(csr, 0)
        assertEquals(0x30, outer.tag)
        val (info, afterInfo) = read(csr, outer.start)
        val (_, afterAlg) = read(csr, afterInfo)
        val (sig, end) = read(csr, afterAlg)
        assertEquals(csr.size, end)
        assertEquals(0x03, sig.tag)
        val infoBytes = csr.copyOfRange(outer.start, afterInfo)
        val sigBytes = csr.copyOfRange(sig.start + 1, end) // skip the unused-bits byte

        val ok = Signature.getInstance("SHA256withECDSA").run { initVerify(keys.public); update(infoBytes); verify(sigBytes) }
        assertTrue("signature over CertificationRequestInfo verifies", ok)
        assertEquals(0x30, info.tag)
        assertTrue(pem("CERTIFICATE REQUEST", csr).startsWith("-----BEGIN CERTIFICATE REQUEST-----\n"))
    }

    @Test
    fun derLengthsAndOids() {
        assertArrayEquals(byteArrayOf(0x04, 0x02, 1, 2), Der.tlv(0x04, byteArrayOf(1, 2)))
        assertArrayEquals(byteArrayOf(0x04, 0x81.toByte(), 0x80.toByte()), Der.tlv(0x04, ByteArray(0x80)).copyOf(3))
        assertArrayEquals(byteArrayOf(0x04, 0x82.toByte(), 0x01, 0x00), Der.tlv(0x04, ByteArray(0x100)).copyOf(4))
        // ecdsa-with-SHA256, a well-known encoding.
        assertArrayEquals(
            byteArrayOf(0x06, 0x08, 0x2A, 0x86.toByte(), 0x48, 0xCE.toByte(), 0x3D, 0x04, 0x03, 0x02),
            Der.oid(1, 2, 840, 10045, 4, 3, 2),
        )
    }

    private data class Header(val tag: Int, val start: Int)

    /** Reads one DER header at [at]; returns it and where the value ends. */
    private fun read(der: ByteArray, at: Int): Pair<Header, Int> {
        val tag = der[at].toInt() and 0xFF
        var len = der[at + 1].toInt() and 0xFF
        var start = at + 2
        if (len and 0x80 != 0) {
            val n = len and 0x7F
            len = 0
            repeat(n) { len = (len shl 8) or (der[start + it].toInt() and 0xFF) }
            start += n
        }
        return Header(tag, start) to start + len
    }
}
