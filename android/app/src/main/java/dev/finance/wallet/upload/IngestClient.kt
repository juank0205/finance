package dev.finance.wallet.upload

import dev.finance.wallet.capture.RawEvent
import android.net.Network
import java.io.IOException
import java.net.ConnectException
import java.net.NoRouteToHostException
import java.net.Socket
import java.net.SocketTimeoutException
import java.net.UnknownHostException
import java.security.KeyStore
import java.security.Principal
import java.security.PrivateKey
import java.security.cert.X509Certificate
import javax.crypto.Mac
import javax.crypto.SecretKey
import javax.net.ssl.HttpsURLConnection
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLSocketFactory
import javax.net.ssl.TrustManagerFactory
import javax.net.ssl.X509KeyManager

/**
 * Sends events to the Pi over mTLS. Uses the platform's HttpsURLConnection, so the app pulls in no
 * HTTP library. The only server trusted is one with a certificate from [Setup.serverCa], Caddy's own
 * CA on the Pi: the handshake fails before the client certificate or any event is sent to anyone else.
 */
class IngestClient(private val setup: Setup, private val clientKey: PrivateKey, private val hmacKey: SecretKey) {
    private val sockets: SSLSocketFactory = SSLContext.getInstance("TLS").run {
        init(arrayOf(ClientKeyManager(clientKey, setup.clientCert)), trustManagers(setup.serverCa), null)
        socketFactory
    }

    /** Sends one event, through [network] when given (the Wi-Fi the worker was started for). */
    fun send(event: RawEvent, network: Network? = null): Outcome {
        val body = event.toIngestJson().toByteArray(Charsets.UTF_8)
        val timestamp = (System.currentTimeMillis() / 1000).toString()
        val mac = Mac.getInstance("HmacSHA256").apply { init(hmacKey) }
        val signature = requestSignature(mac, "POST", setup.url.path, timestamp, body)

        val conn = (network?.openConnection(setup.url) ?: setup.url.openConnection()) as HttpsURLConnection
        return try {
            conn.sslSocketFactory = sockets
            conn.connectTimeout = 15_000
            conn.readTimeout = 15_000
            conn.requestMethod = "POST"
            conn.doOutput = true
            conn.setFixedLengthStreamingMode(body.size)
            conn.setRequestProperty("Content-Type", "application/json")
            conn.setRequestProperty("X-Finance-Timestamp", timestamp)
            conn.setRequestProperty("X-Finance-Signature", signature)
            conn.outputStream.use { it.write(body) }
            val status = conn.responseCode
            val stream = if (status < 400) conn.inputStream else conn.errorStream
            val message = stream?.use { readSome(it) }.orEmpty()
            outcomeOf(status, message)
        } catch (e: UnknownHostException) {
            notReachable()
        } catch (e: ConnectException) {
            notReachable()
        } catch (e: NoRouteToHostException) {
            notReachable()
        } catch (e: SocketTimeoutException) {
            notReachable()
        } catch (e: IOException) {
            Outcome.Retry("${e.javaClass.simpleName}: ${e.message}".take(300))
        } finally {
            conn.disconnect()
        }
    }

    /** The start of a response body; the Pi's answers are short and only shown in the status line. */
    private fun readSome(stream: java.io.InputStream): String {
        val buf = ByteArray(300)
        var n = 0
        while (n < buf.size) {
            val r = stream.read(buf, n, buf.size - n)
            if (r < 0) break
            n += r
        }
        return String(buf, 0, n, Charsets.UTF_8).trim()
    }

    private fun notReachable() = Outcome.Retry("Pi not reachable (not on home Wi-Fi, or the Pi is off)")

    private fun trustManagers(ca: X509Certificate) = TrustManagerFactory
        .getInstance(TrustManagerFactory.getDefaultAlgorithm())
        .apply { init(KeyStore.getInstance(KeyStore.getDefaultType()).apply { load(null); setCertificateEntry("server", ca) }) }
        .trustManagers
}

/** Offers the Keystore client key and its certificate to every server that asks for one. */
private class ClientKeyManager(private val key: PrivateKey, private val cert: X509Certificate) : X509KeyManager {
    override fun chooseClientAlias(keyType: Array<out String>?, issuers: Array<out Principal>?, socket: Socket?) = ALIAS
    override fun getCertificateChain(alias: String?) = if (alias == ALIAS) arrayOf(cert) else null
    override fun getPrivateKey(alias: String?) = if (alias == ALIAS) key else null
    override fun getClientAliases(keyType: String?, issuers: Array<out Principal>?) = arrayOf(ALIAS)
    override fun getServerAliases(keyType: String?, issuers: Array<out Principal>?) = null
    override fun chooseServerAlias(keyType: String?, issuers: Array<out Principal>?, socket: Socket?) = null

    private companion object {
        const val ALIAS = "client"
    }
}
