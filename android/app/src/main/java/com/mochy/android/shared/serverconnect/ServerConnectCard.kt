package com.mochy.android.shared.serverconnect

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.MochyRunningSpinnerArc
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochySurfaceInput
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.plateGlass
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.auth.ServerUrlNormalizer

/**
 * Pure UI state consumed by [ServerConnectCard] (`NAV-02`, `NAV-03`).
 */
@Immutable
data class ServerConnectState(
    val serverUrlInput: String = "",
    val remarkNameInput: String = "",
    val defaultServerUrl: String = "",
    val isProbing: Boolean = false,
    val isSigningIn: Boolean = false,
    val probedOrigin: String? = null,
    val probedCapabilities: DeploymentCapabilities? = null,
    val errorMessage: String? = null,
)

/**
 * Shared server-connection card supporting build-time default server shortcut (rendered ONLY when
 * [ServerConnectState.defaultServerUrl] is non-blank), custom server URL probing, desktop-local
 * loopback blocking (`identity == "local"`), and Custom Tabs PKCE sign-in launch (`NAV-02`, `NAV-03`).
 */
@Composable
fun ServerConnectCard(
    state: ServerConnectState,
    onServerUrlChange: (String) -> Unit,
    onProbeServer: (normalizedUrl: String) -> Unit,
    onStartSignIn: (origin: String, capabilities: DeploymentCapabilities) -> Unit,
    modifier: Modifier = Modifier,
    onRemarkNameChange: ((String) -> Unit)? = null,
    onConnectDefaultServer: ((defaultUrl: String) -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val normalizedCandidate = remember(state.serverUrlInput) {
        ServerUrlNormalizer.normalize(state.serverUrlInput)
    }
    val canProbe = normalizedCandidate != null && !state.isProbing && !state.isSigningIn
    val showDefaultShortcut = state.defaultServerUrl.isNotBlank()

    Column(
        modifier = modifier
            .fillMaxWidth()
            .plateGlass(
                shape = RoundedCornerShape(MochyRadius.Xxl),
                drawRim = true,
                elevation = MochyElevation.Elev1,
            )
            .padding(20.dp),
        verticalArrangement = Arrangement.spacedBy(16.dp),
    ) {
        if (showDefaultShortcut) {
            MochyButton(
                text = "连接官方服务",
                onClick = {
                    val target = ServerUrlNormalizer.normalize(state.defaultServerUrl)
                        ?: state.defaultServerUrl.trim()
                    if (onConnectDefaultServer != null) {
                        onConnectDefaultServer(target)
                    } else {
                        onProbeServer(target)
                    }
                },
                variant = MochyButtonVariant.Primary,
                size = MochyButtonSize.Large,
                enabled = !state.isProbing && !state.isSigningIn,
                fullWidth = true,
                leadingIcon = {
                    MochyHugeicon(
                        name = MochyIconName.ShieldCheck,
                        tint = tokens.btnPrimaryFg,
                        size = 16.dp,
                    )
                },
            )

            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Box(modifier = Modifier.weight(1f).height(0.5.dp).background(tokens.line))
                MochyText(
                    text = "或连接自部署服务器",
                    style = typography.caption,
                    color = tokens.ink3,
                )
                Box(modifier = Modifier.weight(1f).height(0.5.dp).background(tokens.line))
            }
        }

        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            MochyText(
                text = "服务器地址",
                style = typography.captionMedium,
                color = tokens.inkSoft,
            )
            MochySurfaceInput(
                value = state.serverUrlInput,
                onValueChange = onServerUrlChange,
                placeholder = "https://mochy.example.com",
                enabled = !state.isProbing && !state.isSigningIn,
                keyboardOptions = KeyboardOptions(
                    keyboardType = KeyboardType.Uri,
                    autoCorrectEnabled = false,
                    imeAction = ImeAction.Go,
                ),
                keyboardActions = KeyboardActions(
                    onGo = {
                        val validUrl = normalizedCandidate
                        if (validUrl != null && canProbe) onProbeServer(validUrl)
                    },
                ),
            )
        }

        if (onRemarkNameChange != null) {
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                MochyText(
                    text = "备注名称（可选）",
                    style = typography.captionMedium,
                    color = tokens.inkSoft,
                )
                MochySurfaceInput(
                    value = state.remarkNameInput,
                    onValueChange = onRemarkNameChange,
                    placeholder = "例如：家庭实验室",
                    enabled = !state.isProbing && !state.isSigningIn,
                    keyboardOptions = KeyboardOptions(imeAction = ImeAction.Done),
                )
            }
        }

        MochyButton(
            text = if (state.isProbing) "正在探测服务…" else "探测服务器",
            onClick = {
                val validUrl = normalizedCandidate ?: return@MochyButton
                onProbeServer(validUrl)
            },
            variant = MochyButtonVariant.Quiet,
            size = MochyButtonSize.Large,
            enabled = canProbe,
            fullWidth = true,
            leadingIcon = {
                if (state.isProbing) {
                    MochyRunningSpinnerArc(
                        isDark = tokens.isDark,
                        size = 14.dp,
                        reducedMotion = MochyTheme.reducedMotion,
                        arcColor = tokens.ink,
                        trackColor = tokens.fill2,
                    )
                } else {
                    MochyHugeicon(name = MochyIconName.Globe, tint = tokens.ink, size = 16.dp)
                }
            },
        )

        val capabilities = state.probedCapabilities
        val origin = state.probedOrigin
        when {
            capabilities != null && capabilities.isLocalDesktopOnly -> LocalDesktopBlockCard()
            capabilities != null && !origin.isNullOrBlank() -> ProbedCapabilitiesCard(
                origin = origin,
                capabilities = capabilities,
                isSigningIn = state.isSigningIn,
                onStartSignIn = { onStartSignIn(origin, capabilities) },
            )
        }

        if (!state.errorMessage.isNullOrBlank() && capabilities?.isLocalDesktopOnly != true) {
            val errShape = RoundedCornerShape(MochyRadius.Lg)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(errShape)
                    .background(tokens.dangerSoft, errShape)
                    .padding(horizontal = 12.dp, vertical = 10.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyHugeicon(name = MochyIconName.AlertCircle, tint = tokens.dangerInk, size = 15.dp)
                MochyText(
                    text = state.errorMessage,
                    style = typography.caption,
                    color = tokens.dangerInk,
                )
            }
        }
    }
}
