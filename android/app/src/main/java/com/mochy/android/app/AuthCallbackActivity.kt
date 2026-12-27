package com.mochy.android.app

import android.content.Intent
import android.os.Bundle
import androidx.activity.ComponentActivity

/**
 * `singleTask` OAuth2 PKCE redirect activity receiving `mochy://auth/callback?...` from Android
 * Custom Tabs, forwarding the callback URI directly to [AppContainer.handleAuthCallbackUri],
 * and returning cleanly to [MainActivity].
 */
class AuthCallbackActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        forwardCallbackAndReturn(intent)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        forwardCallbackAndReturn(intent)
    }

    private fun forwardCallbackAndReturn(intent: Intent?) {
        val uriString = intent?.dataString?.takeIf { it.isNotBlank() }
        if (uriString != null) {
            (application as MochyApplication).container.handleAuthCallbackUri(uriString)
        }
        val mainIntent = Intent(this, MainActivity::class.java).apply {
            addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP)
        }
        startActivity(mainIntent)
        finish()
    }
}
