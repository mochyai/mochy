package com.mochy.android.transport.http

import java.io.ByteArrayOutputStream
import java.io.IOException
import okhttp3.Response

/**
 * Declarative specification for an HTTP request routed through [HTTPClient].
 */
data class HttpRequestSpec(
    val method: String,
    val path: String,
    val query: Map<String, String?> = emptyMap(),
    val headers: Map<String, String> = emptyMap(),
    val jsonBody: String? = null,
    val rawBody: ByteArray? = null,
    val contentType: String = "application/json; charset=utf-8",
    val requiresAuth: Boolean = true,
) {
    override fun equals(other: Any?): Boolean {
        if (this === other) return true
        if (other !is HttpRequestSpec) return false
        return method == other.method &&
            path == other.path &&
            query == other.query &&
            headers == other.headers &&
            jsonBody == other.jsonBody &&
            rawBody.contentEquals(other.rawBody) &&
            contentType == other.contentType &&
            requiresAuth == other.requiresAuth
    }

    override fun hashCode(): Int {
        var result = method.hashCode()
        result = 31 * result + path.hashCode()
        result = 31 * result + query.hashCode()
        result = 31 * result + headers.hashCode()
        result = 31 * result + (jsonBody?.hashCode() ?: 0)
        result = 31 * result + (rawBody?.contentHashCode() ?: 0)
        result = 31 * result + contentType.hashCode()
        result = 31 * result + requiresAuth.hashCode()
        return result
    }
}

/**
 * Raw HTTP response payload returned by [HTTPClient.executeRaw] and [HTTPClient.putAbsoluteUrlBytes].
 */
data class HttpRawResponse(
    val statusCode: Int,
    val headers: Map<String, String>,
    val bytes: ByteArray,
) {
    val bodyText: String get() = bytes.decodeToString()

    override fun equals(other: Any?): Boolean {
        if (this === other) return true
        if (other !is HttpRawResponse) return false
        return statusCode == other.statusCode &&
            headers == other.headers &&
            bytes.contentEquals(other.bytes)
    }

    override fun hashCode(): Int {
        var result = statusCode
        result = 31 * result + headers.hashCode()
        result = 31 * result + bytes.contentHashCode()
        return result
    }
}

/**
 * Reads an OkHttp response body into memory while enforcing an optional [maxBytes] cap so
 * oversized responses fail fast with [IOException] instead of exhausting heap.
 */
internal fun readBoundedResponseBytes(response: Response, maxBytes: Long?): ByteArray {
    val body = response.body ?: return ByteArray(0)
    if (maxBytes == null) return body.bytes()
    require(maxBytes >= 0L) { "maxBytes must be non-negative" }
    val declared = body.contentLength()
    if (declared > maxBytes) {
        throw IOException("Response size ($declared bytes) exceeds limit ($maxBytes bytes)")
    }
    val initialCap = if (declared in 1L..65_536L) declared.toInt() else 8_192
    val out = ByteArrayOutputStream(initialCap)
    val buffer = ByteArray(8_192)
    var total = 0L
    body.byteStream().use { input ->
        while (true) {
            val read = input.read(buffer)
            if (read == -1) break
            total += read
            if (total > maxBytes) {
                throw IOException("Response size exceeded limit ($maxBytes bytes)")
            }
            out.write(buffer, 0, read)
        }
    }
    return out.toByteArray()
}
