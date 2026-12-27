package com.mochy.android.transport.api

import com.mochy.android.domain.workspace.CloudSpaceDeleteImpact
import com.mochy.android.domain.workspace.WorldBusyConflict
import com.mochy.android.transport.http.ApiError
import com.mochy.android.transport.http.HTTPClient
import java.net.URLEncoder
import java.nio.charset.StandardCharsets
import java.time.Instant
import java.time.format.DateTimeParseException
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.doubleOrNull
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.longOrNull

internal fun encodePathSegment(raw: String): String =
    URLEncoder.encode(raw, StandardCharsets.UTF_8).replace("+", "%20")

internal inline fun <reified T> HTTPClient.decodeJson(raw: String, context: String): T =
    try {
        json.decodeFromString<T>(raw)
    } catch (e: SerializationException) {
        throw ApiError.Serialization("Failed to decode $context: ${e.message}", e)
    } catch (e: IllegalArgumentException) {
        throw ApiError.Serialization("Invalid payload for $context: ${e.message}", e)
    }

internal fun HTTPClient.parseJsonElementOrThrow(raw: String, context: String): JsonElement =
    try {
        json.parseToJsonElement(raw)
    } catch (e: SerializationException) {
        throw ApiError.Serialization("Failed to parse $context JSON: ${e.message}", e)
    } catch (e: IllegalArgumentException) {
        throw ApiError.Serialization("Invalid $context JSON: ${e.message}", e)
    }

internal fun parseIso8601ToEpochMs(raw: String?): Long? {
    val trimmed = raw?.trim().orEmpty()
    if (trimmed.isEmpty()) return null
    return try {
        Instant.parse(trimmed).toEpochMilli()
    } catch (e: DateTimeParseException) {
        null
    }
}

internal fun parseEpochSecondsOrMs(value: Long?): Long? {
    val v = value ?: return null
    if (v <= 0L) return null
    return if (v < 10_000_000_000L) v * 1_000L else v
}

internal fun JsonObject.str(key: String): String? =
    (this[key] as? JsonPrimitive)?.contentOrNull

internal fun JsonObject.long(key: String): Long? =
    (this[key] as? JsonPrimitive)?.longOrNull

internal fun JsonObject.int(key: String): Int? =
    (this[key] as? JsonPrimitive)?.intOrNull

internal fun JsonObject.bool(key: String): Boolean? =
    (this[key] as? JsonPrimitive)?.booleanOrNull

internal fun JsonObject.double(key: String): Double? =
    (this[key] as? JsonPrimitive)?.doubleOrNull

internal fun JsonObject.obj(key: String): JsonObject? =
    this[key] as? JsonObject

internal fun JsonObject.arr(key: String): JsonArray? =
    this[key] as? JsonArray

@Serializable
private data class DeleteConflictWire(
    val error: String = "",
    val message: String = "",
    val impact: CloudSpaceDeleteImpact? = null,
)

/**
 * Decodes a 409 `delete_impact_changed` / `delete_confirmation_required` payload into
 * a [CloudSpaceDeleteImpact] when present on [error].
 */
internal fun HTTPClient.parseDeleteImpactConflict(error: ApiError.Http): CloudSpaceDeleteImpact? {
    if (!error.isConflict) return null
    val wire = try {
        json.decodeFromString<DeleteConflictWire>(error.body)
    } catch (e: SerializationException) {
        return null
    } catch (e: IllegalArgumentException) {
        return null
    }
    if (wire.error != "delete_impact_changed" && wire.error != "delete_confirmation_required") {
        return null
    }
    return wire.impact
}

@Serializable
private data class WorldBusyConflictWire(
    val error: String = "",
    val message: String = "",
    @SerialName("active_holds")
    val activeHolds: List<String> = emptyList(),
)

/**
 * Decodes a 409 `world_busy` error body into a structured [WorldBusyConflict].
 */
internal fun HTTPClient.parseWorldBusyConflict(error: ApiError.Http): WorldBusyConflict? {
    if (!error.isConflict) return null
    val wire = try {
        json.decodeFromString<WorldBusyConflictWire>(error.body)
    } catch (e: SerializationException) {
        return null
    } catch (e: IllegalArgumentException) {
        return null
    }
    val code = wire.error.ifBlank { error.errorCode.orEmpty() }
    if (code != "world_busy") return null
    return WorldBusyConflict(
        error = "world_busy",
        activeHolds = wire.activeHolds,
    )
}
