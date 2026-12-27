package com.mochy.android.features.onboarding

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.absolutePadding
import androidx.compose.foundation.layout.captionBar
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.TabletopPaneTarget
import com.mochy.android.designsystem.components.rememberTabletopPanePlacement
import com.mochy.android.designsystem.symbols.AgentSymbol
import com.mochy.android.designsystem.symbols.AgentSymbolState
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.auth.ServerProfile
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.navigation.MochyPageHeader
import com.mochy.android.shared.navigation.interactiveImeDismissOnScroll
import com.mochy.android.shared.serverconnect.SavedServersSection
import com.mochy.android.shared.serverconnect.ServerConnectCard
import com.mochy.android.shared.serverconnect.ServerConnectState
import com.mochy.android.stores.AppSessionStore
import com.mochy.android.stores.AuthStatus
import kotlinx.coroutines.launch

/**
 * Full-screen onboarding and multi-server connection experience rendered transparently over the
 * root Layer-0 `MochyWindowCanvas` (`ANDROID-NATIVE-R2-04`).
 *
 * Displays the Mochy brand mark with an expressive [AgentSymbol], [ServerConnectCard] (including
 * optional build-time [defaultServerUrl] quick-entry, `/api/capabilities` probing, desktop
 * `identity == "local"` blocking, and Custom Tabs OAuth2 PKCE trigger), and [SavedServersSection]
 * whenever saved server profiles exist.
 */
@Composable
fun OnboardingScreen(
    sessionStore: AppSessionStore,
    onLaunchAuthorizeUrl: (authorizeUrl: String) -> Unit,
    modifier: Modifier = Modifier,
    defaultServerUrl: String = "",
    onServerActivated: ((ServerProfile) -> Unit)? = null,
    isSheetMode: Boolean = false,
    onDismissSheet: (() -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val adaptiveMetrics = LocalMochyAdaptiveMetrics.current
    val density = LocalDensity.current
    val tactile = LocalTactileEngine.current
    val scope = rememberCoroutineScope()
    val sessionState by sessionStore.state.collectAsStateWithLifecycle()
    var originWindowXdp by remember { mutableFloatStateOf(0f) }
    var originWindowYdp by remember { mutableFloatStateOf(0f) }

    var serverUrlInput by rememberSaveable {
        mutableStateOf(sessionState.activeServer?.baseUrl.orEmpty())
    }
    var remarkNameInput by rememberSaveable {
        mutableStateOf(sessionState.activeServer?.displayName.orEmpty())
    }
    var prefilledServerId by rememberSaveable {
        mutableStateOf(sessionState.activeServer?.id)
    }

    LaunchedEffect(sessionState.activeServer?.id, sessionState.authStatus) {
        val active = sessionState.activeServer ?: return@LaunchedEffect
        val shouldPrefill = serverUrlInput.isBlank() ||
            (sessionState.authStatus == AuthStatus.SessionExpired && prefilledServerId != active.id)
        if (shouldPrefill) {
            serverUrlInput = active.baseUrl
            remarkNameInput = active.displayName
            prefilledServerId = active.id
        }
    }

    val agentSymbolState = when {
        sessionState.authStatus == AuthStatus.Probing ||
            sessionState.isSigningIn ||
            sessionState.authStatus == AuthStatus.Authenticating -> AgentSymbolState.WORKING
        sessionState.isLocalDesktopBlocked ||
            !sessionState.errorMessage.isNullOrBlank() -> AgentSymbolState.FAILED
        sessionState.probedCapabilities != null -> AgentSymbolState.DONE
        else -> AgentSymbolState.REST
    }

    val connectState = ServerConnectState(
        serverUrlInput = serverUrlInput,
        remarkNameInput = remarkNameInput,
        defaultServerUrl = defaultServerUrl,
        isProbing = sessionState.authStatus == AuthStatus.Probing,
        isSigningIn = sessionState.isSigningIn || sessionState.authStatus == AuthStatus.Authenticating,
        probedOrigin = sessionState.probedBaseUrl,
        probedCapabilities = sessionState.probedCapabilities,
        errorMessage = sessionState.errorMessage,
    )

    val topSafeInsets = WindowInsets.statusBars
        .union(WindowInsets.captionBar)
        .union(WindowInsets.displayCutout)
        .only(WindowInsetsSides.Top)
    val horizontalCutoutInsets = WindowInsets.displayCutout
        .only(WindowInsetsSides.Horizontal)
    val bottomSideSafeInsets = WindowInsets.navigationBars
        .union(WindowInsets.ime)
        .union(WindowInsets.displayCutout)
        .only(WindowInsetsSides.Bottom + WindowInsetsSides.Horizontal)

    BoxWithConstraints(
        modifier = modifier
            .fillMaxSize()
            .onGloballyPositioned { coords ->
                val pos = coords.positionInWindow()
                with(density) {
                    val xDp = pos.x.toDp().value
                    val yDp = pos.y.toDp().value
                    if (xDp != originWindowXdp) originWindowXdp = xDp
                    if (yDp != originWindowYdp) originWindowYdp = yDp
                }
            },
    ) {
        val isShortHeight = adaptiveMetrics.isShortLandscapeCompact ||
            adaptiveMetrics.heightDp < 540f ||
            maxHeight.value < 540f
        val horizontalPad = if (adaptiveMetrics.isUltraNarrowCompact) 16.dp else 20.dp
        val verticalGap = if (isShortHeight) 12.dp else 20.dp
        val containerLeftInRootDp = originWindowXdp - adaptiveMetrics.windowOriginXDp
        val (verticalHingeLeftPadDp, verticalHingeRightPadDp) = adaptiveMetrics.resolveVerticalHingeAvoidancePadding(
            containerLeftInWindowDp = containerLeftInRootDp,
            containerRightInWindowDp = containerLeftInRootDp + maxWidth.value,
            includeSeparating = true,
            basePadDp = 0f,
        )
        val tabletopPlacement = rememberTabletopPanePlacement(
            metrics = adaptiveMetrics,
            containerHeightDp = maxHeight.value,
            originWindowYdp = originWindowYdp,
            minLowerPaneDp = 220f,
            panePaddingReserveDp = 16f,
        )
        val useTabletopSplit = !isSheetMode && tabletopPlacement.target != TabletopPaneTarget.FULL

        val watermarkSize = when {
            isShortHeight -> 140.dp
            adaptiveMetrics.isUltraNarrowCompact -> 172.dp
            else -> 220.dp
        }

        if (!isSheetMode) {
            AgentSymbol(
                tint = tokens.watermark,
                size = watermarkSize,
                state = AgentSymbolState.REST,
                strokeScale = 0.45f,
                reducedMotion = true,
                modifier = Modifier
                    .align(Alignment.BottomEnd)
                    .offset(x = 36.dp, y = 28.dp)
                    .graphicsLayer { rotationZ = -12f }
                    .clearAndSetSemantics {},
            )
        }

        val formContent: @Composable () -> Unit = {
            ServerConnectCard(
                state = connectState,
                onServerUrlChange = { serverUrlInput = it },
                onRemarkNameChange = { remarkNameInput = it },
                onProbeServer = { normalizedUrl ->
                    scope.launch {
                        val caps = sessionStore.probeServer(normalizedUrl)
                        if (caps != null && !caps.isLocalDesktopOnly) {
                            tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                        } else {
                            tactile?.trigger(TactileBoundary.RUN_ENDED)
                        }
                    }
                },
                onConnectDefaultServer = { targetUrl ->
                    serverUrlInput = targetUrl
                    scope.launch {
                        val caps = sessionStore.probeServer(targetUrl)
                        if (caps != null && !caps.isLocalDesktopOnly) {
                            tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                            val authUrl = sessionStore.preparePkceAuthorizeUrl(
                                baseUrl = targetUrl,
                                capabilities = caps,
                                displayName = remarkNameInput.trim().ifBlank { null },
                            )
                            if (authUrl != null) onLaunchAuthorizeUrl(authUrl)
                        } else {
                            tactile?.trigger(TactileBoundary.RUN_ENDED)
                        }
                    }
                },
                onStartSignIn = { origin, capabilities ->
                    val authUrl = sessionStore.preparePkceAuthorizeUrl(
                        baseUrl = origin,
                        capabilities = capabilities,
                        displayName = remarkNameInput.trim().ifBlank { null },
                    )
                    if (authUrl != null) onLaunchAuthorizeUrl(authUrl)
                },
            )

            if (sessionState.savedServers.isNotEmpty()) {
                SavedServersSection(
                    servers = sessionState.savedServers,
                    activeServerId = sessionState.activeServer?.id,
                    onSelectServer = { profile ->
                        val switched = sessionStore.switchServer(profile.id)
                        if (switched) {
                            serverUrlInput = profile.baseUrl
                            remarkNameInput = profile.displayName
                            prefilledServerId = profile.id
                            onServerActivated?.invoke(profile)
                            if (sessionStore.state.value.authStatus != AuthStatus.Authenticated) {
                                scope.launch { sessionStore.probeServer(profile.baseUrl) }
                            }
                        }
                    },
                    onRemoveServer = { profile -> sessionStore.removeServer(profile.id) },
                )
            }
        }

        val foldTopLocalDp = adaptiveMetrics.foldTopInLocalDp(originWindowYdp) ?: 0f
        val showUpperBrandHeader = useTabletopSplit && tabletopPlacement.target == TabletopPaneTarget.LOWER
        val showInlineBrandHeader = !showUpperBrandHeader
        val formTopPadDp = if (useTabletopSplit) tabletopPlacement.containerTopPadDp.dp else 0.dp
        val formBottomPadDp = if (useTabletopSplit) tabletopPlacement.containerBottomPadDp.dp else 0.dp
        val formInsets = when {
            !useTabletopSplit -> bottomSideSafeInsets
            tabletopPlacement.target == TabletopPaneTarget.LOWER -> bottomSideSafeInsets
            else -> topSafeInsets.union(horizontalCutoutInsets)
        }

        if (showUpperBrandHeader) {
            val upperPaneHeightDp = foldTopLocalDp.coerceAtLeast(120f)
            Box(
                modifier = Modifier
                    .align(Alignment.TopCenter)
                    .fillMaxWidth()
                    .height(upperPaneHeightDp.dp)
                    .absolutePadding(left = verticalHingeLeftPadDp.dp, right = verticalHingeRightPadDp.dp)
                    .windowInsetsPadding(topSafeInsets)
                    .windowInsetsPadding(horizontalCutoutInsets)
                    .padding(horizontal = horizontalPad),
                contentAlignment = Alignment.Center,
            ) {
                OnboardingBrandHeader(false, agentSymbolState, reducedMotion, compact = upperPaneHeightDp < 240f)
            }
        }

        // Single stable form call-site keeps input focus and IME open while tabletop placement
        // shifts between lower and upper half-panes as the keyboard opens or closes.
        Column(
            modifier = Modifier
                .fillMaxSize()
                .absolutePadding(left = verticalHingeLeftPadDp.dp, right = verticalHingeRightPadDp.dp)
                .padding(top = formTopPadDp, bottom = formBottomPadDp)
                .interactiveImeDismissOnScroll()
                .verticalScroll(rememberScrollState()),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            if (isSheetMode) {
                MochyPageHeader(
                    title = "添加服务器",
                    applyStatusBarPadding = false,
                    modifier = Modifier.windowInsetsPadding(horizontalCutoutInsets),
                    actions = {
                        if (onDismissSheet != null) {
                            MochyButton("取消", onDismissSheet, variant = MochyButtonVariant.Ghost, size = MochyButtonSize.Small)
                        }
                    },
                )
            }
            val innerTopPad = when {
                useTabletopSplit -> 12.dp
                isSheetMode -> if (isShortHeight) 8.dp else 16.dp
                else -> if (isShortHeight) 16.dp else 44.dp
            }
            val innerBottomPad = when {
                useTabletopSplit -> 12.dp
                isShortHeight -> 20.dp
                else -> 40.dp
            }
            Column(
                modifier = Modifier
                    .widthIn(max = 480.dp)
                    .fillMaxWidth()
                    .let { mod ->
                        if (!isSheetMode && !useTabletopSplit) mod.windowInsetsPadding(topSafeInsets) else mod
                    }
                    .windowInsetsPadding(formInsets)
                    .padding(start = horizontalPad, end = horizontalPad, top = innerTopPad, bottom = innerBottomPad),
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(if (useTabletopSplit) 12.dp else verticalGap),
            ) {
                if (showInlineBrandHeader) {
                    OnboardingBrandHeader(
                        isSheetMode = isSheetMode,
                        agentState = agentSymbolState,
                        reducedMotion = reducedMotion,
                        compact = isShortHeight || tabletopPlacement.target == TabletopPaneTarget.UPPER,
                    )
                }
                key("onboarding_form_content") {
                    formContent()
                }
            }
        }
    }
}
