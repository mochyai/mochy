package com.mochy.android.transport.network

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.util.Log
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow

/**
 * Observes platform network reachability so streaming clients and retry loops can react
 * immediately to offline/online transitions.
 */
interface NetworkConnectivityMonitor {
    val isOnline: StateFlow<Boolean>
    fun start()
    fun stop()
}

/**
 * Production [NetworkConnectivityMonitor] backed by [ConnectivityManager.registerDefaultNetworkCallback].
 * Requires `android.permission.ACCESS_NETWORK_STATE` in `AndroidManifest.xml`.
 */
class AndroidNetworkConnectivityMonitor(
    context: Context,
) : NetworkConnectivityMonitor {
    private val connectivityManager =
        context.applicationContext.getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager
    private val lock = Any()
    private var registeredCallback: ConnectivityManager.NetworkCallback? = null

    private val _isOnline = MutableStateFlow(readCurrentOnlineState())
    override val isOnline: StateFlow<Boolean> = _isOnline.asStateFlow()

    override fun start() {
        val manager = connectivityManager ?: return
        synchronized(lock) {
            if (registeredCallback != null) return
            val callback = object : ConnectivityManager.NetworkCallback() {
                override fun onAvailable(network: Network) {
                    _isOnline.value = readCurrentOnlineState()
                }

                override fun onCapabilitiesChanged(
                    network: Network,
                    networkCapabilities: NetworkCapabilities,
                ) {
                    _isOnline.value = networkCapabilities.hasValidatedInternet()
                }

                override fun onLost(network: Network) {
                    // Re-query activeNetwork rather than assuming offline so Wi-Fi <-> cellular
                    // handoffs do not emit a transient false offline transition.
                    _isOnline.value = readCurrentOnlineState()
                }

                override fun onUnavailable() {
                    _isOnline.value = false
                }
            }
            try {
                _isOnline.value = readCurrentOnlineState()
                manager.registerDefaultNetworkCallback(callback)
                registeredCallback = callback
            } catch (e: SecurityException) {
                Log.w(TAG, "Missing ACCESS_NETWORK_STATE permission for connectivity monitor", e)
            } catch (e: RuntimeException) {
                Log.w(TAG, "Failed to register default network callback", e)
            }
        }
    }

    override fun stop() {
        val manager = connectivityManager ?: return
        val callback = synchronized(lock) {
            val current = registeredCallback
            registeredCallback = null
            current
        } ?: return
        try {
            manager.unregisterNetworkCallback(callback)
        } catch (e: IllegalArgumentException) {
            Log.w(TAG, "Network callback was already unregistered", e)
        }
    }

    private fun readCurrentOnlineState(): Boolean {
        val manager = connectivityManager ?: return true
        return try {
            val network = manager.activeNetwork ?: return false
            val capabilities = manager.getNetworkCapabilities(network) ?: return false
            capabilities.hasValidatedInternet()
        } catch (e: SecurityException) {
            Log.w(TAG, "Missing ACCESS_NETWORK_STATE permission while checking network state", e)
            true
        }
    }

    private fun NetworkCapabilities.hasValidatedInternet(): Boolean =
        hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET) &&
            hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED)

    companion object {
        private const val TAG = "NetworkConnectivity"
    }
}

/**
 * Deterministic in-memory [NetworkConnectivityMonitor] for tests, previews, and headless runtimes.
 */
class InMemoryNetworkConnectivityMonitor(
    initialOnline: Boolean = true,
) : NetworkConnectivityMonitor {
    private val _isOnline = MutableStateFlow(initialOnline)
    override val isOnline: StateFlow<Boolean> = _isOnline.asStateFlow()

    var isStarted: Boolean = false
        private set

    override fun start() {
        isStarted = true
    }

    override fun stop() {
        isStarted = false
    }

    fun setOnline(online: Boolean) {
        _isOnline.value = online
    }
}
