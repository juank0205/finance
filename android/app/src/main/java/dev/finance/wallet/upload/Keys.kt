package dev.finance.wallet.upload

import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.security.keystore.KeyProtection
import java.security.KeyPairGenerator
import java.security.KeyStore
import java.security.PrivateKey
import java.security.PublicKey
import java.security.Signature
import java.security.spec.ECGenParameterSpec
import javax.crypto.SecretKey
import javax.crypto.spec.SecretKeySpec

/**
 * Both upload secrets live in the Android Keystore, which never hands key material back to the app:
 * the TLS client key is generated there, and the HMAC key is imported once from the setup file.
 */
object Keys {
    private const val CLIENT = "ingest-client"
    private const val HMAC = "ingest-hmac"

    /** The certificate's common name; ca.sh signs whatever the CSR names. */
    const val COMMON_NAME = "finance-phone"

    private fun store() = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }

    fun clientPublicKey(): PublicKey? = store().getCertificate(CLIENT)?.publicKey

    fun clientPrivateKey(): PrivateKey? = store().getKey(CLIENT, null) as PrivateKey?

    /** Creates the TLS client key unless it exists. A new key would need a new certificate. */
    fun ensureClientKey(): PublicKey {
        clientPublicKey()?.let { return it }
        val spec = KeyGenParameterSpec.Builder(CLIENT, KeyProperties.PURPOSE_SIGN)
            .setAlgorithmParameterSpec(ECGenParameterSpec("secp256r1"))
            // TLS may hand the Keystore an already hashed message (NONE) or ask it to hash.
            .setDigests(KeyProperties.DIGEST_NONE, KeyProperties.DIGEST_SHA256, KeyProperties.DIGEST_SHA384)
            .build()
        return KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, "AndroidKeyStore")
            .apply { initialize(spec) }
            .generateKeyPair()
            .public
    }

    /** A PEM certificate request for the client key, for `ca.sh csr`. */
    fun clientCsr(): String {
        val public = ensureClientKey()
        val private = checkNotNull(clientPrivateKey())
        val der = certificationRequest(COMMON_NAME, public.encoded) { data ->
            Signature.getInstance("SHA256withECDSA").run { initSign(private); update(data); sign() }
        }
        return pem("CERTIFICATE REQUEST", der)
    }

    fun importHmacKey(raw: ByteArray) {
        store().setEntry(
            HMAC,
            KeyStore.SecretKeyEntry(SecretKeySpec(raw, KeyProperties.KEY_ALGORITHM_HMAC_SHA256)),
            KeyProtection.Builder(KeyProperties.PURPOSE_SIGN).build(),
        )
    }

    fun hmacKey(): SecretKey? = store().getKey(HMAC, null) as SecretKey?
}
