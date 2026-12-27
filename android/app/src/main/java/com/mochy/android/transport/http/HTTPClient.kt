package com.mochy.android.transport.http

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.transport.TransportConfig
import java.io.IOException
import java.util.Locale
import java.util.concurrent.TimeUnit
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.json.Json
import okhttp3.Call
import okhttp3.Callback
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import okhttp3.MediaType.Companion.toMediaTypeOrNull
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener

/**
 * Immutable auth state captured once at request dispatch so HTTP/SSE headers and 401 expiry
 * checks always reference the exact same server URL, identity scope, bearer token, and epoch.
 */
data class AuthSnapshot(
    val serverUrl: String,
    val scope: ServerIdentityScope? = null,
    val token: String? = null,
    val epoch: Long = 0L,
)

/**
 * Shared L1 HTTP transport wrapping OkHttp with Bearer auth injection, cooperative coroutine
 * cancellation, structured [ApiError] mapping, and WebSocket creation.
 */
class HTTPClient(
    val baseUrlProvider: () -> String,
    val bearerTokenProvider: suspend () -> String?,
    val onUnauthorized: (() -> Unit)? = null,
    val json: Json = DefaultJson,
    private val config: TransportConfig = TransportConfig(),
    private val okHttpClient: OkHttpClient = defaultOkHttpClient(config),
    val onUnauthorizedWithContext: ((failedBaseUrl: String, failedToken: String?) -> Unit)? = null,
    val authSnapshotProvider: (suspend () -> AuthSnapshot)? = null,
    val onUnauthorizedSnapshot: ((AuthSnapshot) -> Unit)? = null,
) {
    companion object {
        @OptIn(ExperimentalSerializationApi::class)
        val DefaultJson: Json = Json {
            ignoreUnknownKeys = true
            encodeDefaults = true
            explicitNulls = false
        }

        const val USER_AGENT: String = "Mochy-Android/0.7.0"

        fun defaultOkHttpClient(config: TransportConfig = TransportConfig()): OkHttpClient = OkHttpClient.Builder()
            .connectTimeout(config.connectTimeoutMillis, TimeUnit.MILLISECONDS)
            .readTimeout(config.readTimeoutMillis, TimeUnit.MILLISECONDS)
            .writeTimeout(config.writeTimeoutMillis, TimeUnit.MILLISECONDS)
            .followRedirects(true)
            .build()
    }

    suspend fun executeRaw(
        spec: HttpRequestSpec,
        maxResponseBytes: Long? = null,
    ): HttpRawResponse {
        val snapshot = readAuthSnapshot(includeToken = spec.requiresAuth)
        return executeRawWithSnapshot(snapshot, spec, maxResponseBytes)
    }

    internal suspend fun executeRawWithSnapshot(
        snapshot: AuthSnapshot,
        spec: HttpRequestSpec,
        maxResponseBytes: Long? = null,
    ): HttpRawResponse {
        val url = buildUrlFromBase(snapshot.serverUrl, spec.path, spec.query)
        val requestBuilder = Request.Builder()
            .url(url)
            .header("User-Agent", config.userAgent)

        val dispatchedToken = if (spec.requiresAuth) snapshot.token?.trim()?.ifEmpty { null } else null
        if (dispatchedToken != null) {
            requestBuilder.header("Authorization", "Bearer $dispatchedToken")
        }

        for ((name, value) in spec.headers) {
            requestBuilder.header(name, value)
        }

        val normalizedMethod = spec.method.uppercase(Locale.ROOT)
        val body = buildRequestBody(normalizedMethod, spec)
        requestBuilder.method(normalizedMethod, body)

        return executeAndValidate(
            request = requestBuilder.build(),
            triggerUnauthorizedOn401 = spec.requiresAuth,
            failedSnapshot = snapshot.copy(token = dispatchedToken),
            maxResponseBytes = maxResponseBytes,
        )
    }

    suspend fun getText(
        path: String,
        query: Map<String, String?> = emptyMap(),
        requiresAuth: Boolean = true,
    ): String = executeRaw(
        HttpRequestSpec(method = "GET", path = path, query = query, requiresAuth = requiresAuth),
    ).bodyText

    suspend fun getBytes(
        path: String,
        query: Map<String, String?> = emptyMap(),
        requiresAuth: Boolean = true,
        maxBytes: Long? = null,
    ): ByteArray = executeRaw(
        HttpRequestSpec(method = "GET", path = path, query = query, requiresAuth = requiresAuth),
        maxResponseBytes = maxBytes,
    ).bytes

    internal suspend fun getBytesWithSnapshot(
        snapshot: AuthSnapshot,
        path: String,
        query: Map<String, String?> = emptyMap(),
        requiresAuth: Boolean = true,
        maxBytes: Long? = null,
    ): ByteArray = executeRawWithSnapshot(
        snapshot = snapshot,
        spec = HttpRequestSpec(method = "GET", path = path, query = query, requiresAuth = requiresAuth),
        maxResponseBytes = maxBytes,
    ).bytes

    /**
     * Fetches text from an absolute URL without attaching Bearer auth or firing 401 callbacks,
     * reusing this client's shared OkHttp connection pool and dispatcher.
     */
    suspend fun getTextUnauthenticatedAbsolute(
        absoluteUrl: String,
        query: Map<String, String?> = emptyMap(),
    ): String {
        val parsedUrl = buildUrlFromBase("", absoluteUrl, query)
        val request = Request.Builder()
            .url(parsedUrl)
            .header("User-Agent", config.userAgent)
            .get()
            .build()
        return executeAndValidate(
            request = request,
            triggerUnauthorizedOn401 = false,
            failedSnapshot = AuthSnapshot(serverUrl = absoluteUrl.trim().trimEnd('/')),
            maxResponseBytes = null,
        ).bodyText
    }

    suspend fun postJsonText(
        path: String,
        jsonBody: String? = null,
        query: Map<String, String?> = emptyMap(),
        requiresAuth: Boolean = true,
    ): String = sendJsonText("POST", path, jsonBody, query, requiresAuth)

    suspend fun putJsonText(
        path: String,
        jsonBody: String? = null,
        query: Map<String, String?> = emptyMap(),
        requiresAuth: Boolean = true,
    ): String = sendJsonText("PUT", path, jsonBody, query, requiresAuth)

    suspend fun patchJsonText(
        path: String,
        jsonBody: String? = null,
        query: Map<String, String?> = emptyMap(),
        requiresAuth: Boolean = true,
    ): String = sendJsonText("PATCH", path, jsonBody, query, requiresAuth)

    suspend fun deleteText(
        path: String,
        query: Map<String, String?> = emptyMap(),
        jsonBody: String? = null,
        requiresAuth: Boolean = true,
    ): String = sendJsonText("DELETE", path, jsonBody, query, requiresAuth)

    private suspend fun sendJsonText(
        method: String,
        path: String,
        jsonBody: String?,
        query: Map<String, String?>,
        requiresAuth: Boolean,
    ): String = executeRaw(
        HttpRequestSpec(
            method = method,
            path = path,
            query = query,
            jsonBody = jsonBody,
            requiresAuth = requiresAuth,
        ),
    ).bodyText

    /**
     * Uploads raw bytes directly to a presigned absolute URL (for S3/localfs Cloud Space uploads)
     * without injecting a Mochy Bearer token unless explicitly supplied in [headers].
     */
    suspend fun putAbsoluteUrlBytes(
        absoluteUrl: String,
        bytes: ByteArray,
        contentType: String,
        headers: Map<String, String> = emptyMap(),
    ): HttpRawResponse {
        val parsedUrl = absoluteUrl.trim().toHttpUrlOrNull()
            ?: throw ApiError.Network("Invalid upload URL: $absoluteUrl")
        val mediaType = contentType.toMediaTypeOrNull()
        val requestBuilder = Request.Builder()
            .url(parsedUrl)
            .header("User-Agent", config.userAgent)
            .put(bytes.toRequestBody(mediaType))

        for ((name, value) in headers) {
            requestBuilder.header(name, value)
        }

        return executeAndValidate(
            request = requestBuilder.build(),
            triggerUnauthorizedOn401 = false,
            failedSnapshot = AuthSnapshot(serverUrl = ""),
            maxResponseBytes = null,
        )
    }

    internal suspend fun readAuthSnapshot(includeToken: Boolean = true): AuthSnapshot {
        val provider = authSnapshotProvider
        if (provider != null) {
            val raw = provider()
            return raw.copy(
                serverUrl = raw.serverUrl.trim().trimEnd('/'),
                token = if (includeToken) raw.token?.trim()?.ifEmpty { null } else null,
            )
        }
        val baseUrl = baseUrlProvider().trim().trimEnd('/')
        val token = if (includeToken) bearerTokenProvider()?.trim()?.ifEmpty { null } else null
        return AuthSnapshot(serverUrl = baseUrl, token = token)
    }

    internal fun notifyUnauthorized(snapshot: AuthSnapshot) {
        val snapshotHandler = onUnauthorizedSnapshot
        val scoped = onUnauthorizedWithContext
        when {
            snapshotHandler != null -> snapshotHandler(snapshot)
            scoped != null -> scoped(snapshot.serverUrl, snapshot.token)
            else -> onUnauthorized?.invoke()
        }
    }

    fun openWebSocket(request: Request, listener: WebSocketListener): WebSocket =
        okHttpClient.newWebSocket(request, listener)

    fun okHttpClient(): OkHttpClient = okHttpClient

    internal fun buildUrl(path: String, query: Map<String, String?>): HttpUrl =
        buildUrlFromBase(baseUrlProvider().trim().trimEnd('/'), path, query)

    internal fun buildUrlFromBase(baseUrl: String, path: String, query: Map<String, String?>): HttpUrl {
        val trimmedPath = path.trim()
        val baseParsed = if (trimmedPath.startsWith("http://", ignoreCase = true) ||
            trimmedPath.startsWith("https://", ignoreCase = true)
        ) {
            trimmedPath.toHttpUrlOrNull()
                ?: throw ApiError.Network("Invalid absolute URL: $trimmedPath")
        } else {
            val base = baseUrl.trim().trimEnd('/')
            if (base.isEmpty()) {
                throw ApiError.Network("Server base URL is not configured")
            }
            val joined = when {
                trimmedPath.isEmpty() -> base
                trimmedPath.startsWith("/") -> "$base$trimmedPath"
                else -> "$base/$trimmedPath"
            }
            joined.toHttpUrlOrNull()
                ?: throw ApiError.Network("Invalid request URL: $joined")
        }

        if (query.isEmpty()) return baseParsed
        val builder = baseParsed.newBuilder()
        for ((key, value) in query) {
            if (value != null) {
                builder.addQueryParameter(key, value)
            }
        }
        return builder.build()
    }

    internal fun parseErrorCode(body: String): String? = ApiError.parseErrorCode(body, json)

    private fun buildRequestBody(method: String, spec: HttpRequestSpec): RequestBody? {
        val mediaType = spec.contentType.toMediaTypeOrNull()
        return when {
            spec.rawBody != null -> spec.rawBody.toRequestBody(mediaType)
            spec.jsonBody != null -> spec.jsonBody.toRequestBody(mediaType)
            method == "POST" || method == "PUT" || method == "PATCH" -> ByteArray(0).toRequestBody(null)
            else -> null
        }
    }

    private suspend fun executeAndValidate(
        request: Request,
        triggerUnauthorizedOn401: Boolean,
        failedSnapshot: AuthSnapshot,
        maxResponseBytes: Long?,
    ): HttpRawResponse {
        val raw = executeCall(request, maxResponseBytes)
        if (raw.statusCode >= 400) {
            val bodyText = raw.bodyText
            val errorCode = parseErrorCode(bodyText)
            if (raw.statusCode == 401 && triggerUnauthorizedOn401) {
                notifyUnauthorized(failedSnapshot)
            }
            throw ApiError.Http(
                statusCode = raw.statusCode,
                body = bodyText,
                errorCode = errorCode,
            )
        }
        return raw
    }

    private suspend fun executeCall(request: Request, maxResponseBytes: Long?): HttpRawResponse =
        suspendCancellableCoroutine { cont ->
            val call = okHttpClient.newCall(request)
            cont.invokeOnCancellation { call.cancel() }
            call.enqueue(
                object : Callback {
                    override fun onFailure(call: Call, e: IOException) {
                        if (cont.isActive) {
                            cont.resumeWithException(
                                ApiError.Network(
                                    detail = e.message ?: "Network request failed",
                                    underlying = e,
                                ),
                            )
                        }
                    }

                    override fun onResponse(call: Call, response: Response) {
                        response.use { resp ->
                            val bytes = try {
                                readBoundedResponseBytes(resp, maxResponseBytes)
                            } catch (e: IOException) {
                                if (cont.isActive) {
                                    cont.resumeWithException(
                                        ApiError.Network(
                                            detail = e.message ?: "Failed reading response body",
                                            underlying = e,
                                        ),
                                    )
                                }
                                return@use
                            }

                            val headersMap = LinkedHashMap<String, String>()
                            for (name in resp.headers.names()) {
                                headersMap[name] = resp.headers.values(name).joinToString(", ")
                            }

                            if (cont.isActive) {
                                cont.resume(
                                    HttpRawResponse(
                                        statusCode = resp.code,
                                        headers = headersMap,
                                        bytes = bytes,
                                    ),
                                )
                            }
                        }
                    }
                },
            )
        }
}
