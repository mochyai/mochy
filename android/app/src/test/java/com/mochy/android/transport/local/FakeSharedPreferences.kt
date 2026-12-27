package com.mochy.android.transport.local

import android.content.SharedPreferences
import java.util.concurrent.ConcurrentHashMap

/**
 * Deterministic pure-JVM [SharedPreferences] fake for L1 persistence and credential contract tests.
 */
internal class FakeSharedPreferences : SharedPreferences {
    private val data = ConcurrentHashMap<String, Any>()
    private val listeners = ConcurrentHashMap.newKeySet<SharedPreferences.OnSharedPreferenceChangeListener>()

    override fun getAll(): MutableMap<String, *> = HashMap(data)

    override fun getString(key: String?, defValue: String?): String? =
        if (key == null) defValue else (data[key] as? String) ?: defValue

    @Suppress("UNCHECKED_CAST")
    override fun getStringSet(key: String?, defValues: MutableSet<String>?): MutableSet<String>? {
        val stored = if (key == null) null else data[key] as? Set<String>
        return stored?.toMutableSet() ?: defValues
    }

    override fun getInt(key: String?, defValue: Int): Int =
        if (key == null) defValue else (data[key] as? Int) ?: defValue

    override fun getLong(key: String?, defValue: Long): Long =
        if (key == null) defValue else (data[key] as? Long) ?: defValue

    override fun getFloat(key: String?, defValue: Float): Float =
        if (key == null) defValue else (data[key] as? Float) ?: defValue

    override fun getBoolean(key: String?, defValue: Boolean): Boolean =
        if (key == null) defValue else (data[key] as? Boolean) ?: defValue

    override fun contains(key: String?): Boolean = key != null && data.containsKey(key)

    override fun edit(): SharedPreferences.Editor = FakeEditor()

    override fun registerOnSharedPreferenceChangeListener(
        listener: SharedPreferences.OnSharedPreferenceChangeListener?,
    ) {
        if (listener != null) listeners.add(listener)
    }

    override fun unregisterOnSharedPreferenceChangeListener(
        listener: SharedPreferences.OnSharedPreferenceChangeListener?,
    ) {
        if (listener != null) listeners.remove(listener)
    }

    private inner class FakeEditor : SharedPreferences.Editor {
        private var clearRequested = false
        private val pending = LinkedHashMap<String, Any?>()

        override fun putString(key: String?, value: String?): SharedPreferences.Editor = apply {
            if (key != null) pending[key] = value
        }

        override fun putStringSet(
            key: String?,
            values: MutableSet<String>?,
        ): SharedPreferences.Editor = apply {
            if (key != null) pending[key] = values?.toSet()
        }

        override fun putInt(key: String?, value: Int): SharedPreferences.Editor = apply {
            if (key != null) pending[key] = value
        }

        override fun putLong(key: String?, value: Long): SharedPreferences.Editor = apply {
            if (key != null) pending[key] = value
        }

        override fun putFloat(key: String?, value: Float): SharedPreferences.Editor = apply {
            if (key != null) pending[key] = value
        }

        override fun putBoolean(key: String?, value: Boolean): SharedPreferences.Editor = apply {
            if (key != null) pending[key] = value
        }

        override fun remove(key: String?): SharedPreferences.Editor = apply {
            if (key != null) pending[key] = null
        }

        override fun clear(): SharedPreferences.Editor = apply {
            clearRequested = true
        }

        override fun commit(): Boolean {
            applyChanges()
            return true
        }

        override fun apply() {
            applyChanges()
        }

        private fun applyChanges() {
            val modifiedKeys = LinkedHashSet<String>()
            if (clearRequested) {
                modifiedKeys.addAll(data.keys)
                data.clear()
            }
            for ((key, value) in pending) {
                if (value == null) {
                    data.remove(key)
                } else {
                    data[key] = value
                }
                modifiedKeys.add(key)
            }
            for (listener in listeners) {
                for (key in modifiedKeys) {
                    listener.onSharedPreferenceChanged(this@FakeSharedPreferences, key)
                }
            }
        }
    }
}
