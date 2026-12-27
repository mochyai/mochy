package com.mochy.android.app

import android.content.Intent
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.core.view.WindowInsetsControllerCompat

/**
 * Single edge-to-edge host activity delegating composition to [MochyRootShell], syncing
 * light/dark system bar icon appearance with resolved [com.mochy.android.designsystem.tokens.MochyTheme],
 * tracking foreground visibility for notification suppression and sync, persisting navigation state,
 * and routing `mochy://` deep-links.
 */
class MainActivity : ComponentActivity() {
    private val appContainer: AppContainer
        get() = (application as MochyApplication).container

    override fun onCreate(savedInstanceState: Bundle?) {
        enableEdgeToEdge()
        super.onCreate(savedInstanceState)

        val container = appContainer
        if (savedInstanceState != null) {
            restoreNavigationState(container, savedInstanceState)
        } else {
            dispatchIncomingIntent(intent)
        }

        setContent {
            MochyRootShell(
                container = container,
                onDarkThemeResolved = { isDark -> applySystemBarAppearance(isDark) },
            )
        }
    }

    override fun onSaveInstanceState(outState: Bundle) {
        super.onSaveInstanceState(outState)
        val saved = appContainer.saveNavigationState()
        for ((key, value) in saved) {
            outState.putString(key, value)
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        dispatchIncomingIntent(intent)
    }

    override fun onStart() {
        super.onStart()
        appContainer.setAppInForeground(true)
        appContainer.handleForeground()
    }

    override fun onStop() {
        appContainer.setAppInForeground(false)
        super.onStop()
    }

    private fun restoreNavigationState(container: AppContainer, savedInstanceState: Bundle) {
        val values = buildMap {
            for (key in AppNavigationState.PERSISTED_KEYS) {
                savedInstanceState.getString(key)?.let { put(key, it) }
            }
        }
        if (values.isNotEmpty()) {
            container.restoreNavigationState(values)
        }
    }

    private fun dispatchIncomingIntent(intent: Intent?) {
        if (InboundShareParser.isShareIntent(intent)) {
            appContainer.handleInboundShareIntent(intent)
            return
        }
        val uriString = intent?.dataString?.takeIf { it.isNotBlank() }
        if (uriString != null) {
            appContainer.handleDeepLinkUri(uriString)
            return
        }
        val extras = intent?.extras ?: return
        val payload = buildMap {
            for (key in MochyPushMessagingService.KNOWN_PAYLOAD_KEYS) {
                extras.getString(key)?.takeIf { it.isNotBlank() }?.let { put(key, it) }
            }
        }
        if (payload.isNotEmpty()) {
            appContainer.handlePushPayload(payload)
        }
    }

    private fun applySystemBarAppearance(isDark: Boolean) {
        val controller = WindowInsetsControllerCompat(window, window.decorView)
        controller.isAppearanceLightStatusBars = !isDark
        controller.isAppearanceLightNavigationBars = !isDark
    }
}
