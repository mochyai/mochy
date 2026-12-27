package com.mochy.android.transport

/**
 * Immutable transport baseline configuration owned exclusively by L1 Transport.
 */
data class TransportConfig(
    val connectTimeoutMillis: Long = 15_000L,
    val readTimeoutMillis: Long = 60_000L,
    val writeTimeoutMillis: Long = 60_000L,
    val userAgent: String = "Mochy-Android/0.7.0",
)
