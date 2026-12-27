package com.mochy.android.stores

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.auth.PKCEChallengePair
import com.mochy.android.domain.auth.ServerProfile
import com.mochy.android.domain.auth.UserInfo

enum class AuthStatus { Unauthenticated, Probing, Authenticating, Authenticated, SessionExpired }

data class AppSessionUiState(
    val savedServers: List<ServerProfile> = emptyList(),
    val activeServer: ServerProfile? = null,
    val activeUser: UserInfo? = null,
    val activeScope: ServerIdentityScope? = null,
    val pendingPkce: PKCEChallengePair? = null,
    val pendingServerId: String? = null,
    val isSigningIn: Boolean = false,
    val authStatus: AuthStatus = AuthStatus.Unauthenticated,
    val isProvisionalOffline: Boolean = false,
    val probedCapabilities: DeploymentCapabilities? = null,
    val probedBaseUrl: String? = null,
    val isLocalDesktopBlocked: Boolean = false,
    val errorMessage: String? = null,
)
