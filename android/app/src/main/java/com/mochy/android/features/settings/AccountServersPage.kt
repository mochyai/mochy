package com.mochy.android.features.settings

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyConfirmDialog
import com.mochy.android.designsystem.components.MochySheetScaffold
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.auth.ServerUrlNormalizer
import com.mochy.android.domain.auth.UserInfo
import com.mochy.android.shared.serverconnect.SavedServersSection
import com.mochy.android.shared.serverconnect.ServerConnectCard
import com.mochy.android.shared.serverconnect.ServerConnectState
import com.mochy.android.stores.AppSessionStore
import com.mochy.android.stores.AuthStatus
import com.mochy.android.stores.SettingsStore
import kotlinx.coroutines.launch

/**
 * Section 1 — Account profile, sign-out confirmation, saved multi-server switching/removal,
 * and self-hosted server addition via `/api/capabilities` + Custom Tabs PKCE.
 */
@Composable
internal fun AccountServersPage(
    appSessionStore: AppSessionStore,
    settingsStore: SettingsStore,
    defaultServerUrl: String,
    onLaunchAuthorizeUrl: (String) -> Unit,
    modifier: Modifier = Modifier,
) {
    val sessionState by appSessionStore.state.collectAsStateWithLifecycle()
    val settingsState by settingsStore.state.collectAsStateWithLifecycle()
    val scope = rememberCoroutineScope()

    var showSignOutDialog by remember { mutableStateOf(false) }
    var showAddServerSheet by remember { mutableStateOf(false) }
    var serverUrlInput by remember { mutableStateOf("") }
    var remarkNameInput by remember { mutableStateOf("") }

    val user: UserInfo? = settingsState.account ?: sessionState.activeUser
    val activeHost = sessionState.activeServer?.baseUrl?.let(ServerUrlNormalizer::displayHost).orEmpty()

    Box(modifier = modifier.fillMaxSize()) {
        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 112.dp),
            verticalArrangement = Arrangement.spacedBy(24.dp),
        ) {
            if (!settingsState.errorMessage.isNullOrBlank()) {
                item(key = "err") {
                    SettingsStatusBanner(
                        message = settingsState.errorMessage.orEmpty(),
                        isError = true,
                        onDismiss = settingsStore::clearMessages,
                    )
                }
            }

            item(key = "profile") {
                MochySettingsGroup(title = "当前账户") {
                    UserProfileCard(
                        user = user,
                        activeHost = activeHost,
                        isOffline = sessionState.isProvisionalOffline,
                    )
                    if (user != null) {
                        MochyButton(
                            text = "退出登录",
                            onClick = { showSignOutDialog = true },
                            variant = MochyButtonVariant.Danger,
                            size = MochyButtonSize.Large,
                            fullWidth = true,
                            leadingIcon = {
                                MochyHugeicon(
                                    name = MochyIconName.LogOut,
                                    tint = MochyTheme.tokens.dangerInk,
                                    size = 16.dp,
                                )
                            },
                            modifier = Modifier.padding(top = 8.dp),
                        )
                    }
                }
            }

            item(key = "saved_servers") {
                MochySettingsGroup(title = "已连接服务器") {
                    if (sessionState.savedServers.isNotEmpty()) {
                        SavedServersSection(
                            servers = sessionState.savedServers,
                            activeServerId = sessionState.activeServer?.id,
                            onSelectServer = { profile -> appSessionStore.switchServer(profile.id) },
                            onRemoveServer = { profile -> appSessionStore.removeServer(profile.id) },
                            title = "切换或管理服务器档案",
                        )
                    } else {
                        MochyText(
                            text = "尚未保存其他服务器连接。",
                            style = MochyTheme.typography.caption,
                            color = MochyTheme.tokens.ink3,
                            modifier = Modifier.padding(horizontal = 4.dp, vertical = 4.dp),
                        )
                    }

                    MochyButton(
                        text = "添加服务器",
                        onClick = {
                            serverUrlInput = ""
                            remarkNameInput = ""
                            showAddServerSheet = true
                        },
                        variant = MochyButtonVariant.Quiet,
                        size = MochyButtonSize.Large,
                        fullWidth = true,
                        leadingIcon = {
                            MochyHugeicon(
                                name = MochyIconName.Plus,
                                tint = MochyTheme.tokens.accentInk,
                                size = 16.dp,
                            )
                        },
                        modifier = Modifier.padding(top = 8.dp),
                    )
                }
            }
        }

        MochySheetScaffold(
            visible = showAddServerSheet,
            onDismissRequest = {
                appSessionStore.cancelPendingAuth()
                showAddServerSheet = false
            },
            sheetTitle = "添加服务器",
        ) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .windowInsetsPadding(WindowInsets.navigationBars)
                    .padding(horizontal = 16.dp, vertical = 12.dp),
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                MochyText(
                    text = "添加自部署服务器",
                    style = MochyTheme.typography.heading,
                    color = MochyTheme.tokens.ink,
                )
                ServerConnectCard(
                    state = ServerConnectState(
                        serverUrlInput = serverUrlInput,
                        remarkNameInput = remarkNameInput,
                        defaultServerUrl = defaultServerUrl,
                        isProbing = sessionState.authStatus == AuthStatus.Probing,
                        isSigningIn = sessionState.authStatus == AuthStatus.Authenticating,
                        probedOrigin = sessionState.probedBaseUrl,
                        probedCapabilities = sessionState.probedCapabilities,
                        errorMessage = sessionState.errorMessage,
                    ),
                    onServerUrlChange = { serverUrlInput = it },
                    onRemarkNameChange = { remarkNameInput = it },
                    onProbeServer = { normalized ->
                        scope.launch { appSessionStore.probeServer(normalized) }
                    },
                    onConnectDefaultServer = { defaultUrl ->
                        serverUrlInput = defaultUrl
                        scope.launch { appSessionStore.probeServer(defaultUrl) }
                    },
                    onStartSignIn = { origin, capabilities ->
                        val authUrl = appSessionStore.preparePkceAuthorizeUrl(
                            baseUrl = origin,
                            capabilities = capabilities,
                            displayName = remarkNameInput.takeIf { it.isNotBlank() },
                        )
                        if (!authUrl.isNullOrBlank()) {
                            onLaunchAuthorizeUrl(authUrl)
                            showAddServerSheet = false
                        }
                    },
                )
            }
        }

        MochyConfirmDialog(
            visible = showSignOutDialog,
            title = "退出登录？",
            body = "退出后将清除本机当前服务器会话凭据，需要重新登录才能继续使用。",
            confirmLabel = "退出登录",
            isDanger = true,
            onConfirm = {
                showSignOutDialog = false
                scope.launch { appSessionStore.signOut() }
            },
            onDismissRequest = { showSignOutDialog = false },
        )
    }
}

@Composable
private fun UserProfileCard(
    user: UserInfo?,
    activeHost: String,
    isOffline: Boolean,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val cardShape = RoundedCornerShape(MochyRadius.Lg)
    val displayName = user?.name?.takeIf { it.isNotBlank() }
        ?: user?.email?.takeIf { it.isNotBlank() }
        ?: "本地用户"
    val initial = displayName.firstOrNull()?.uppercaseChar()?.toString() ?: "M"

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(cardShape)
            .background(tokens.fill1, cardShape)
            .padding(16.dp),
        horizontalArrangement = Arrangement.spacedBy(14.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(
            modifier = Modifier
                .size(56.dp)
                .clip(CircleShape)
                .background(tokens.accentFill1, CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            if (user != null) {
                MochyText(
                    text = initial,
                    style = typography.displayXL,
                    color = tokens.accentInk,
                )
            } else {
                MochyHugeicon(name = MochyIconName.User, tint = tokens.accentInk, size = 24.dp)
            }
        }

        Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            Row(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyText(
                    text = displayName,
                    style = typography.heading,
                    color = tokens.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                if (user?.isAdmin == true) {
                    MochyBadge(text = "管理员", variant = MochyBadgeVariant.Brand)
                }
                if (isOffline) {
                    MochyBadge(text = "离线缓存", variant = MochyBadgeVariant.Warn)
                }
            }
            if (!user?.email.isNullOrBlank() && user?.email != displayName) {
                MochyText(
                    text = user?.email.orEmpty(),
                    style = typography.caption,
                    color = tokens.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            MochyText(
                text = if (activeHost.isNotBlank()) activeHost else "多用户认证未启用",
                style = typography.metaMono,
                color = tokens.ink3,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}
