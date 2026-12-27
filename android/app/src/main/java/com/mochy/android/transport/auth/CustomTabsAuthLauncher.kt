package com.mochy.android.transport.auth

import android.app.Activity
import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.util.Log
import androidx.browser.customtabs.CustomTabsIntent
import java.util.Locale

/**
 * Launches OAuth2 PKCE authorization URLs and external links in Android Custom Tabs,
 * falling back safely to [Intent.ACTION_VIEW] when no Custom Tabs provider is installed.
 */
class CustomTabsAuthLauncher {

    fun launchAuthorizeUrl(
        context: Context,
        authorizeUrl: String,
        preferCustomTabs: Boolean = true,
    ): Boolean = launchUrlInternal(
        context = context,
        url = authorizeUrl,
        preferCustomTabs = preferCustomTabs,
    )

    fun launchExternalUrl(
        context: Context,
        url: String,
        openInCustomTab: Boolean = true,
    ): Boolean = launchUrlInternal(
        context = context,
        url = url,
        preferCustomTabs = openInCustomTab,
    )

    private fun launchUrlInternal(
        context: Context,
        url: String,
        preferCustomTabs: Boolean,
    ): Boolean {
        val uri = parseHttpUri(url) ?: return false

        if (preferCustomTabs) {
            try {
                val customTabsIntent = CustomTabsIntent.Builder()
                    .setShowTitle(true)
                    .build()
                if (context !is Activity) {
                    customTabsIntent.intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                }
                customTabsIntent.launchUrl(context, uri)
                return true
            } catch (e: ActivityNotFoundException) {
                Log.w(TAG, "Custom Tabs provider unavailable, falling back to ACTION_VIEW", e)
            } catch (e: SecurityException) {
                Log.w(TAG, "Custom Tabs launch blocked by security policy, falling back to ACTION_VIEW", e)
            }
        }

        val viewIntent = Intent(Intent.ACTION_VIEW, uri).apply {
            addCategory(Intent.CATEGORY_BROWSABLE)
            if (context !is Activity) {
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            }
        }
        return try {
            context.startActivity(viewIntent)
            true
        } catch (e: ActivityNotFoundException) {
            Log.e(TAG, "No browser activity available to handle URL", e)
            false
        } catch (e: SecurityException) {
            Log.e(TAG, "Browser activity launch denied by security policy", e)
            false
        }
    }

    private fun parseHttpUri(rawUrl: String): Uri? {
        val trimmed = rawUrl.trim()
        if (trimmed.isEmpty()) return null
        val uri = Uri.parse(trimmed)
        val scheme = uri.scheme?.lowercase(Locale.ROOT)
        if (scheme != "http" && scheme != "https") {
            Log.w(TAG, "Refusing to launch non-HTTP(S) URL scheme: $scheme")
            return null
        }
        return uri
    }

    companion object {
        private const val TAG = "CustomTabsAuthLauncher"
    }
}
