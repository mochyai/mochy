package com.mochy.android.transport.local

import android.content.Context
import android.content.SharedPreferences
import android.util.Log
import com.mochy.android.domain.session.DisplayPreferences
import com.mochy.android.transport.http.HTTPClient
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.Json

/**
 * Local persistence for [DisplayPreferences] JSON in [SharedPreferences].
 * Preserves lossless cross-device JSON fields such as `conversationPeek` and `fileInspectorStyle`.
 */
class LocalPreferencesPersistence(
    private val prefs: SharedPreferences,
    private val json: Json = HTTPClient.DefaultJson,
) {
    constructor(
        context: Context,
        prefsName: String = DEFAULT_PREFS_NAME,
        json: Json = HTTPClient.DefaultJson,
    ) : this(
        prefs = context.getSharedPreferences(prefsName, Context.MODE_PRIVATE),
        json = json,
    )

    fun load(): DisplayPreferences {
        val raw = prefs.getString(KEY_DISPLAY_PREFERENCES, null) ?: return DisplayPreferences()
        return try {
            json.decodeFromString(DisplayPreferences.serializer(), raw)
        } catch (e: SerializationException) {
            Log.w(TAG, "Corrupt DisplayPreferences JSON; falling back to defaults", e)
            DisplayPreferences()
        } catch (e: IllegalArgumentException) {
            Log.w(TAG, "Invalid DisplayPreferences payload; falling back to defaults", e)
            DisplayPreferences()
        }
    }

    fun save(preferences: DisplayPreferences) {
        val encoded = json.encodeToString(DisplayPreferences.serializer(), preferences)
        prefs.edit().putString(KEY_DISPLAY_PREFERENCES, encoded).apply()
    }

    fun reset() {
        prefs.edit().remove(KEY_DISPLAY_PREFERENCES).apply()
    }

    companion object {
        private const val TAG = "LocalPrefsPersistence"
        private const val KEY_DISPLAY_PREFERENCES = "prefs.display_preferences"

        const val DEFAULT_PREFS_NAME: String = "mochy_display_preferences"
    }
}
