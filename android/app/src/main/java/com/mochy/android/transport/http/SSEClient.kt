package com.mochy.android.transport.http

import android.util.Log
import java.io.IOException
import java.util.Locale
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.channelFlow
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody

/**
 * Single Server-Sent Events (SSE) frame parsed from a `text/event-stream` HTTP response.
 */
data class SseFrame(
    val id: String? = null,
    val event: String? = null,
    val data: String,
)

/**
 * Streaming SSE client built on top of [HTTPClient]'s OkHttp connection pool with a finite idle
 * read timeout watchdog, `Last-Event-ID` resume support, and immediate socket cancellation on
 * collector cancel.
 */
class SSEClient(
    private val httpClient: HTTPClient,
    private val readTimeoutMillis: Long = DEFAULT_READ_TIMEOUT_MS,
    private val onUnauthorized: (() -> Unit)? = null,
    private val onUnauthorizedWithContext: ((failedBaseUrl: String, failedToken: String?) -> Unit)? = null,
    private val onUnauthorizedSnapshot: ((AuthSnapshot) -> Unit)? = null,
) {
    init {
        require(readTimeoutMillis >= 0L) { "readTimeoutMillis must be non-negative" }
    }

    fun stream(
        path: String,
        query: Map<String, String?> = emptyMap(),
        lastEventId: String? = null,
        headers: Map<String, String> = emptyMap(),
        method: String = "GET",
        jsonBody: String? = null,
    ): Flow<SseFrame> = channelFlow {
        val authSnapshot = httpClient.readAuthSnapshot()
        val url = httpClient.buildUrlFromBase(authSnapshot.serverUrl, path, query)
        val token = authSnapshot.token
        val requestBuilder = Request.Builder()
            .url(url)
            .header("User-Agent", HTTPClient.USER_AGENT)
            .header("Accept", "text/event-stream")
            .header("Cache-Control", "no-cache")

        if (token != null) {
            requestBuilder.header("Authorization", "Bearer $token")
        }
        val trimmedLastId = lastEventId?.trim()
        if (!trimmedLastId.isNullOrEmpty()) {
            requestBuilder.header("Last-Event-ID", trimmedLastId)
        }
        for ((name, value) in headers) {
            requestBuilder.header(name, value)
        }

        val normalizedMethod = method.uppercase(Locale.ROOT)
        val requestBody = when {
            jsonBody != null -> jsonBody.toRequestBody(JSON_MEDIA_TYPE)
            normalizedMethod == "POST" || normalizedMethod == "PUT" || normalizedMethod == "PATCH" ->
                ByteArray(0).toRequestBody(null)
            else -> null
        }
        requestBuilder.method(normalizedMethod, requestBody)

        val sseOkHttp = httpClient.okHttpClient().newBuilder()
            .readTimeout(readTimeoutMillis, TimeUnit.MILLISECONDS)
            .build()
        val call = sseOkHttp.newCall(requestBuilder.build())

        // Cancel the underlying socket immediately when the collecting coroutine enters
        // cancelling state so blocked readUtf8Line() calls unblock without waiting for EOF.
        val cancelWatcher = launch(start = CoroutineStart.UNDISPATCHED) {
            try {
                awaitCancellation()
            } finally {
                call.cancel()
            }
        }

        try {
            withContext(Dispatchers.IO) {
                val response = try {
                    call.execute()
                } catch (e: IOException) {
                    currentCoroutineContext().ensureActive()
                    throw ApiError.Network(e.message ?: "SSE connection failed", e)
                }

                response.use { resp ->
                    if (resp.code >= 400) {
                        val bodyText = try {
                            resp.body?.string().orEmpty()
                        } catch (e: IOException) {
                            currentCoroutineContext().ensureActive()
                            Log.w(TAG, "Failed reading SSE HTTP ${resp.code} error body", e)
                            ""
                        }
                        val errorCode = httpClient.parseErrorCode(bodyText)
                        if (resp.code == 401) {
                            notifyUnauthorized(authSnapshot)
                        }
                        throw ApiError.Http(
                            statusCode = resp.code,
                            body = bodyText,
                            errorCode = errorCode,
                        )
                    }

                    val source = resp.body?.source()
                        ?: throw ApiError.Network("SSE response contained an empty body")

                    var currentId: String? = null
                    var currentEvent: String? = null
                    val dataLines = mutableListOf<String>()

                    while (currentCoroutineContext().isActive) {
                        val line = try {
                            source.readUtf8Line()
                        } catch (e: IOException) {
                            currentCoroutineContext().ensureActive()
                            throw ApiError.Network(e.message ?: "SSE stream interrupted", e)
                        } ?: break

                        if (line.isEmpty()) {
                            if (dataLines.isNotEmpty()) {
                                send(
                                    SseFrame(
                                        id = currentId,
                                        event = currentEvent,
                                        data = dataLines.joinToString("\n"),
                                    ),
                                )
                            }
                            currentId = null
                            currentEvent = null
                            dataLines.clear()
                            continue
                        }

                        // Leading colon denotes an SSE comment or heartbeat frame.
                        if (line.startsWith(':')) continue

                        val colonIdx = line.indexOf(':')
                        val field: String
                        val value: String
                        if (colonIdx >= 0) {
                            field = line.substring(0, colonIdx)
                            val rawValue = line.substring(colonIdx + 1)
                            value = if (rawValue.startsWith(' ')) rawValue.substring(1) else rawValue
                        } else {
                            field = line
                            value = ""
                        }

                        when (field) {
                            "data" -> dataLines.add(value)
                            "event" -> currentEvent = value.ifEmpty { null }
                            "id" -> {
                                if (!value.contains('\u0000')) {
                                    currentId = value.ifEmpty { null }
                                }
                            }
                        }
                    }
                }
            }
        } catch (e: CancellationException) {
            throw e
        } finally {
            cancelWatcher.cancel()
            call.cancel()
        }
    }

    private fun notifyUnauthorized(snapshot: AuthSnapshot) {
        when {
            onUnauthorizedSnapshot != null -> onUnauthorizedSnapshot.invoke(snapshot)
            onUnauthorizedWithContext != null -> onUnauthorizedWithContext.invoke(snapshot.serverUrl, snapshot.token)
            onUnauthorized != null -> onUnauthorized.invoke()
            else -> httpClient.notifyUnauthorized(snapshot)
        }
    }

    companion object {
        private const val TAG = "SSEClient"
        const val DEFAULT_READ_TIMEOUT_MS: Long = 65_000L
        private val JSON_MEDIA_TYPE = "application/json; charset=utf-8".toMediaType()
    }
}
