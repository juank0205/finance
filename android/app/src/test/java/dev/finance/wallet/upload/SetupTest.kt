package dev.finance.wallet.upload

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import java.security.KeyFactory
import java.security.spec.X509EncodedKeySpec
import java.util.Base64

class SetupTest {
    private val key = publicKey(
        "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEBRgC8uORe8Mdf00HDz6OIdYJ9ifE" +
            "2sswpmKvSlR7th5L4dPZTlAaNQ2iXKFSoW7SiF0EWyTRd/VvM16cWG/nVw==",
    )
    private val hmac = Base64.getEncoder().encodeToString(ByteArray(32) { it.toByte() })

    private fun bundle(
        url: String = "https://localhost:8443/v1/events",
        hmacKey: String = hmac,
        cert: String = CERT_A,
        ca: String = "",
    ) = JSONObject().put("url", url).put("hmac_key", hmacKey).put("client_cert", cert).put("server_ca", ca).toString()

    @Test
    fun acceptsAMatchingCertificate() {
        val b = parseSetup(bundle(ca = CERT_B), key)
        assertEquals("https://localhost:8443/v1/events", b.setup.url.toString())
        assertEquals(32, b.hmacKey.size)
        assertTrue(b.setup.serverCa != null)
        assertNull(parseSetup(bundle(), key).setup.serverCa) // empty: trust the system CAs
    }

    @Test
    fun rejectsBadBundles() {
        val bad = mapOf(
            "plain http" to bundle(url = "http://localhost:8443/v1/events"),
            "other path" to bundle(url = "https://localhost:8443/v1/other"),
            "short key" to bundle(hmacKey = Base64.getEncoder().encodeToString(ByteArray(16))),
            "certificate for another key" to bundle(cert = CERT_B),
        )
        for ((name, json) in bad) {
            assertThrows(name, Exception::class.java) { parseSetup(json, key) }
        }
        assertThrows("no key yet", Exception::class.java) { parseSetup(bundle(), null) }
    }

    private fun publicKey(b64: String) =
        KeyFactory.getInstance("EC").generatePublic(X509EncodedKeySpec(Base64.getDecoder().decode(b64)))

    private companion object {
        // Self-signed, valid until 2126; generated with openssl for these tests only.
        const val CERT_A = """-----BEGIN CERTIFICATE-----
MIIBhzCCAS2gAwIBAgIUTbK22KV2sOeMxnteHvAZWj5rgP8wCgYIKoZIzj0EAwIw
GDEWMBQGA1UEAwwNZmluYW5jZS1waG9uZTAgFw0yNjExMjcyMzU4NDFaGA8yMTI2
MTEwMzIzNTg0MVowGDEWMBQGA1UEAwwNZmluYW5jZS1waG9uZTBZMBMGByqGSM49
AgEGCCqGSM49AwEHA0IABAUYAvLjkXvDHX9NBw8+jiHWCfYnxNrLMKZir0pUe7Ye
S+HT2U5QGjUNolyhUqFu0ohdBFsk0Xf1bzNenFhv51ejUzBRMB0GA1UdDgQWBBSD
BAu3jsDpLjPDC1V9lSe592otSzAfBgNVHSMEGDAWgBSDBAu3jsDpLjPDC1V9lSe5
92otSzAPBgNVHRMBAf8EBTADAQH/MAoGCCqGSM49BAMCA0gAMEUCIH7GkiVprE6H
QmYT/GWrfRqNvATx0Ev1bznoULxhewLLAiEA9KKmIYPKYy8agq5tk6/ub56CfQT1
QCwlmbKG0sAa67E=
-----END CERTIFICATE-----
"""
        const val CERT_B = """-----BEGIN CERTIFICATE-----
MIIBhjCCAS2gAwIBAgIUIDJaGEm1Kzr/CL8FK3tTLrkiClswCgYIKoZIzj0EAwIw
GDEWMBQGA1UEAwwNZmluYW5jZS1waG9uZTAgFw0yNjExMjcyMzU4NDFaGA8yMTI2
MTEwMzIzNTg0MVowGDEWMBQGA1UEAwwNZmluYW5jZS1waG9uZTBZMBMGByqGSM49
AgEGCCqGSM49AwEHA0IABMBQs9Z+G8CDcAXD/UjDgjCvK+BhMLKVYKSpVMXi7AIc
JsGCYPOBj3HB9aISMnEqHsz2y2faBwxZX+O1XAm49mejUzBRMB0GA1UdDgQWBBRZ
kMPR8AA20Z7PJzKqBxwF/ywHtTAfBgNVHSMEGDAWgBRZkMPR8AA20Z7PJzKqBxwF
/ywHtTAPBgNVHRMBAf8EBTADAQH/MAoGCCqGSM49BAMCA0cAMEQCICuE77qNeU8X
1v+cErcQjtjKpvo4QmnMdYtVG/eHyB+KAiA50QqrxQP1bgiBt+IcL2Z0OTpNSo+K
gPWkNbQ9vApytw==
-----END CERTIFICATE-----
"""
    }
}
