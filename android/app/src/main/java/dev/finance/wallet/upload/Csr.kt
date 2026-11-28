package dev.finance.wallet.upload

import java.io.ByteArrayOutputStream
import java.util.Base64

/**
 * A PKCS#10 certificate request for an EC P-256 key, built by hand because Android has no public API
 * for it. The private key stays in the Keystore: [sign] receives the bytes to sign and returns an
 * ECDSA-with-SHA-256 signature (DER), as `Signature("SHA256withECDSA")` produces.
 *
 * The PC signs it with `edge/scripts/ca.sh csr`, which also checks the signature.
 */
fun certificationRequest(commonName: String, subjectPublicKeyInfo: ByteArray, sign: (ByteArray) -> ByteArray): ByteArray {
    val subject = Der.seq(Der.set(Der.seq(Der.oid(2, 5, 4, 3), Der.utf8(commonName))))
    val info = Der.seq(Der.integer0(), subject, subjectPublicKeyInfo, Der.tlv(0xA0, ByteArray(0)))
    val ecdsaWithSha256 = Der.seq(Der.oid(1, 2, 840, 10045, 4, 3, 2))
    return Der.seq(info, ecdsaWithSha256, Der.bitString(sign(info)))
}

/** PEM with 64-character lines, as openssl writes it. */
fun pem(type: String, der: ByteArray): String {
    val body = Base64.getMimeEncoder(64, "\n".toByteArray()).encodeToString(der)
    return "-----BEGIN $type-----\n$body\n-----END $type-----\n"
}

/** Just enough DER for [certificationRequest]. */
internal object Der {
    fun tlv(tag: Int, content: ByteArray): ByteArray {
        val n = content.size
        val length = when {
            n < 0x80 -> byteArrayOf(n.toByte())
            n < 0x100 -> byteArrayOf(0x81.toByte(), n.toByte())
            n < 0x10000 -> byteArrayOf(0x82.toByte(), (n shr 8).toByte(), n.toByte())
            else -> throw IllegalArgumentException("DER value of $n bytes is too long")
        }
        return byteArrayOf(tag.toByte()) + length + content
    }

    fun seq(vararg parts: ByteArray) = tlv(0x30, concat(parts))

    fun set(vararg parts: ByteArray) = tlv(0x31, concat(parts))

    fun integer0() = tlv(0x02, byteArrayOf(0))

    fun utf8(s: String) = tlv(0x0C, s.toByteArray(Charsets.UTF_8))

    fun bitString(bytes: ByteArray) = tlv(0x03, byteArrayOf(0) + bytes) // 0 unused bits

    fun oid(vararg arcs: Long): ByteArray {
        val out = ByteArrayOutputStream()
        out.write((arcs[0] * 40 + arcs[1]).toInt())
        for (arc in arcs.drop(2)) {
            // Base 128, most significant group first, high bit set on all but the last.
            var groups = listOf((arc and 0x7F).toInt())
            var rest = arc shr 7
            while (rest > 0) {
                groups = listOf(((rest and 0x7F) or 0x80).toInt()) + groups
                rest = rest shr 7
            }
            groups.forEach(out::write)
        }
        return tlv(0x06, out.toByteArray())
    }

    private fun concat(parts: Array<out ByteArray>): ByteArray {
        val out = ByteArrayOutputStream()
        parts.forEach(out::write)
        return out.toByteArray()
    }
}
