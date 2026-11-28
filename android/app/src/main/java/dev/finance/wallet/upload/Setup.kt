package dev.finance.wallet.upload

import android.content.Context
import org.json.JSONObject
import java.io.ByteArrayInputStream
import java.io.File
import java.net.URL
import java.security.PublicKey
import java.security.cert.CertificateFactory
import java.security.cert.X509Certificate
import java.util.Base64

/**
 * Where uploads go and how the connection is trusted. Built on the PC by `edge/scripts/phone-setup.sh`
 * as setup.json, pushed into the app's folder with adb, imported once and then deleted:
 *
 *     {"url": "https://192.168.1.50:8443/v1/events", "hmac_key": "<base64>",
 *      "client_cert": "<PEM signed by the private CA>", "server_ca": "<PEM: Caddy's root on the Pi>"}
 *
 * The Pi is reached on the home LAN by IP, with a certificate from Caddy's own CA, which is the only
 * server certificate the app trusts.
 *
 * The HMAC key goes into the Keystore; the rest, which is not secret, into the app's private storage.
 */
data class Setup(val url: URL, val clientCert: X509Certificate, val serverCa: X509Certificate)

class SetupBundle(val setup: Setup, val hmacKey: ByteArray)

/** Parses and checks setup.json. [clientKey] is the Keystore key the certificate must be for. */
fun parseSetup(json: String, clientKey: PublicKey?): SetupBundle {
    val o = JSONObject(json)
    val url = URL(o.getString("url"))
    require(url.protocol == "https") { "url must be https" }
    require(url.path == "/v1/events") { "url path must be /v1/events" }

    val hmac = Base64.getDecoder().decode(o.getString("hmac_key").trim())
    require(hmac.size >= 32) { "hmac_key is ${hmac.size} bytes, need at least 32" }

    val cert = certificate(o.getString("client_cert"))
    requireNotNull(clientKey) { "create the key first" }
    require(cert.publicKey.encoded.contentEquals(clientKey.encoded)) {
        "client_cert is for a different key: sign this phone's current CSR"
    }
    cert.checkValidity()

    val caPem = o.optString("server_ca")
    require(caPem.isNotBlank()) { "server_ca is required: Caddy's root certificate from the Pi" }
    return SetupBundle(Setup(url, cert, certificate(caPem)), hmac)
}

private fun certificate(pem: String): X509Certificate =
    CertificateFactory.getInstance("X.509").generateCertificate(ByteArrayInputStream(pem.toByteArray())) as X509Certificate

/** The imported setup, without the HMAC key, in storage that is never backed up. */
object SetupStore {
    private fun file(context: Context) = File(context.noBackupFilesDir, "ingest-setup.json")

    /** setup.json goes here: adb can write it, other apps cannot read it. */
    fun dropDir(context: Context): File = checkNotNull(context.getExternalFilesDir(null))

    fun load(context: Context): Setup? {
        val f = file(context)
        if (!f.exists()) return null
        val o = JSONObject(f.readText())
        return Setup(
            URL(o.getString("url")),
            certificate(o.getString("client_cert")),
            certificate(o.getString("server_ca")),
        )
    }

    /** Imports dropDir/setup.json and deletes it, whether or not the import worked. */
    fun importDropped(context: Context): Setup {
        val dropped = File(dropDir(context), "setup.json")
        require(dropped.exists()) { "no setup.json in ${dropDir(context)}" }
        try {
            val bundle = parseSetup(dropped.readText(), Keys.clientPublicKey())
            Keys.importHmacKey(bundle.hmacKey)
            val s = bundle.setup
            val o = JSONObject()
                .put("url", s.url.toString())
                .put("client_cert", pem("CERTIFICATE", s.clientCert.encoded))
                .put("server_ca", pem("CERTIFICATE", s.serverCa.encoded))
            file(context).writeText(o.toString())
            return s
        } finally {
            dropped.delete()
        }
    }

    /** Writes the CSR where adb can pull it. */
    fun writeCsr(context: Context): File = File(dropDir(context), "phone.csr").apply { writeText(Keys.clientCsr()) }
}
