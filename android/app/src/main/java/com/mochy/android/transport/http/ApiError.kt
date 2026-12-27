package com.mochy.android.transport.http

import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull

/**
 * Typed failure hierarchy surfaced by L1 transport clients.
 */
sealed class ApiError(
    override val message: String,
    override val cause: Throwable? = null,
) : Exception(message, cause) {
    data class Http(
        val statusCode: Int,
        val body: String,
        val errorCode: String? = null,
    ) : ApiError(parseUserMessage(statusCode, body)) {
        val isUnauthorized: Boolean get() = statusCode == 401
        val isForbidden: Boolean get() = statusCode == 403
        val isConflict: Boolean get() = statusCode == 409
        val isNotFound: Boolean get() = statusCode == 404
        val userMessage: String get() = message
    }

    data class Network(
        val detail: String,
        val underlying: Throwable? = null,
    ) : ApiError(detail, underlying)

    data class Serialization(
        val detail: String,
        val underlying: Throwable? = null,
    ) : ApiError(detail, underlying)

    companion object {
        private const val MAX_PLAIN_ERROR_LENGTH = 200
        private val envelopeJson = Json { ignoreUnknownKeys = true }

        /**
         * Extracts a machine-readable error code from a JSON error envelope (`code`, string
         * `error`, or nested `error.code`), returning `null` if absent or non-JSON.
         */
        internal fun parseErrorCode(body: String, json: Json = envelopeJson): String? {
            val root = parseEnvelopeObject(body, json) ?: return null
            val codeField = (root["code"] as? JsonPrimitive)?.contentOrNull?.trim()
            if (!codeField.isNullOrEmpty()) return codeField
            val errorElement = root["error"] ?: return null
            return when (errorElement) {
                is JsonPrimitive -> errorElement.contentOrNull?.trim()?.ifEmpty { null }
                is JsonObject -> (errorElement["code"] as? JsonPrimitive)?.contentOrNull?.trim()?.ifEmpty { null }
                else -> null
            }
        }

        /**
         * Extracts a user-friendly message from a JSON error envelope (`message`, nested
         * `error.message`, or string `error`), concise plain text, or a clean HTTP fallback.
         */
        internal fun parseUserMessage(statusCode: Int, body: String): String {
            val fallback = "请求失败 (HTTP $statusCode)"
            val trimmed = body.trim()
            if (trimmed.isEmpty()) return fallback
            if (trimmed.startsWith("{")) {
                val root = parseEnvelopeObject(trimmed, envelopeJson) ?: return fallback
                val topMessage = root.stringField("message")
                if (topMessage != null) return topMessage

                val errorElement = root["error"]
                when (errorElement) {
                    is JsonObject -> errorElement.stringField("message")?.let { return it }
                    is JsonPrimitive -> {
                        if (errorElement.isString) {
                            errorElement.contentOrNull?.trim()?.ifEmpty { null }?.let { return it }
                        }
                    }
                    else -> Unit
                }
                return fallback
            }
            if (!trimmed.startsWith("<") && !trimmed.startsWith("[") && trimmed.length <= MAX_PLAIN_ERROR_LENGTH) {
                return trimmed
            }
            return fallback
        }

        private fun parseEnvelopeObject(body: String, json: Json): JsonObject? {
            val trimmed = body.trim()
            if (trimmed.isEmpty() || !trimmed.startsWith("{")) return null
            return try {
                json.parseToJsonElement(trimmed) as? JsonObject
            } catch (e: SerializationException) {
                null
            } catch (e: IllegalArgumentException) {
                null
            }
        }

        private fun JsonObject.stringField(name: String): String? {
            val primitive = this[name] as? JsonPrimitive ?: return null
            if (!primitive.isString) return null
            return primitive.contentOrNull?.trim()?.ifEmpty { null }
        }
    }
}
