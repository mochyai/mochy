package com.mochy.android.shared.media

import android.net.Uri
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.pager.HorizontalPager
import androidx.compose.foundation.pager.rememberPagerState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.popoverGlass
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.ThemeMode
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.navigation.MochyPredictiveBackHandler
import kotlin.math.abs
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private const val FEEDBACK_RESET_MS = 1600L

/**
 * Immutable image entry rendered inside [ImageLightboxOverlay].
 */
@Immutable
data class LightboxImageItem(
    val id: String,
    val title: String = "",
    val mimeType: String = "image/png",
    val bitmap: ImageBitmap? = null,
    val rawBytes: ByteArray? = null,
    val isLoading: Boolean = false,
    val errorMessage: String? = null,
    val canUseAsReference: Boolean = false,
) {
    override fun equals(other: Any?): Boolean {
        if (this === other) return true
        if (other !is LightboxImageItem) return false
        return id == other.id &&
            title == other.title &&
            mimeType == other.mimeType &&
            bitmap == other.bitmap &&
            rawBytes.contentEquals(other.rawBytes) &&
            isLoading == other.isLoading &&
            errorMessage == other.errorMessage &&
            canUseAsReference == other.canUseAsReference
    }

    override fun hashCode(): Int {
        var result = id.hashCode()
        result = 31 * result + title.hashCode()
        result = 31 * result + mimeType.hashCode()
        result = 31 * result + (bitmap?.hashCode() ?: 0)
        result = 31 * result + (rawBytes?.contentHashCode() ?: 0)
        result = 31 * result + isLoading.hashCode()
        result = 31 * result + (errorMessage?.hashCode() ?: 0)
        result = 31 * result + canUseAsReference.hashCode()
        return result
    }
}

/**
 * Layer-3 full-screen dark media lightbox with multi-image horizontal paging, pinch-zoom
 * (`1x..5x`), pan, vertical swipe-to-dismiss, gallery save, system share, and optional
 * image-reference handoff (`ANDROID-NATIVE-R2-05`).
 */
@Composable
fun ImageLightboxOverlay(
    images: List<LightboxImageItem>,
    initialIndex: Int,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
    onUseAsReference: ((LightboxImageItem) -> Unit)? = null,
    onSaveFeedback: ((Result<Uri>) -> Unit)? = null,
    onShareFeedback: ((Result<Unit>) -> Unit)? = null,
) {
    if (images.isEmpty()) return
    val clampedInitial = initialIndex.coerceIn(0, images.lastIndex)

    MochyTheme(themeMode = ThemeMode.DARK) {
        val tokens = MochyTheme.tokens
        val context = LocalContext.current
        val density = LocalDensity.current
        val scope = rememberCoroutineScope()
        val tactile = LocalTactileEngine.current

        val pagerState = rememberPagerState(initialPage = clampedInitial) { images.size }
        var currentPageZoom by remember { mutableFloatStateOf(LIGHTBOX_MIN_ZOOM) }
        var verticalDismissOffsetPx by remember { mutableFloatStateOf(0f) }
        var savedNotice by remember { mutableStateOf(false) }

        val dismissThresholdPx = with(density) { 120.dp.toPx() }
        val backdropAlpha = (1f - (abs(verticalDismissOffsetPx) / (dismissThresholdPx * 2.5f)))
            .coerceIn(0.35f, 1f)

        MochyPredictiveBackHandler(enabled = true, onBackCompleted = onDismiss)

        LaunchedEffect(pagerState.currentPage) {
            currentPageZoom = LIGHTBOX_MIN_ZOOM
            verticalDismissOffsetPx = 0f
        }

        LaunchedEffect(savedNotice) {
            if (savedNotice) {
                delay(FEEDBACK_RESET_MS)
                savedNotice = false
            }
        }

        val currentItem = images[pagerState.currentPage.coerceIn(0, images.lastIndex)]

        Box(
            modifier = modifier
                .fillMaxSize()
                .background(tokens.canvas.copy(alpha = 0.94f * backdropAlpha)),
        ) {
            HorizontalPager(
                state = pagerState,
                userScrollEnabled = currentPageZoom <= 1.02f,
                modifier = Modifier
                    .fillMaxSize()
                    .graphicsLayer { translationY = verticalDismissOffsetPx },
            ) { pageIndex ->
                LightboxZoomablePage(
                    item = images[pageIndex],
                    isMultiPage = images.size > 1,
                    onZoomChanged = { zoom ->
                        if (pageIndex == pagerState.currentPage) currentPageZoom = zoom
                    },
                    onVerticalDismissDrag = { delta -> verticalDismissOffsetPx += delta },
                    onVerticalDismissEnd = {
                        if (abs(verticalDismissOffsetPx) >= dismissThresholdPx) {
                            onDismiss()
                        } else {
                            verticalDismissOffsetPx = 0f
                        }
                    },
                )
            }

            Row(
                modifier = Modifier
                    .align(Alignment.TopCenter)
                    .fillMaxWidth()
                    .windowInsetsPadding(WindowInsets.statusBars)
                    .padding(horizontal = 12.dp, vertical = 10.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Row(
                    modifier = Modifier
                        .popoverGlass(shape = CircleShape, elevation = MochyElevation.Elev1)
                        .padding(horizontal = 12.dp, vertical = 6.dp),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    if (images.size > 1) {
                        MochyText(
                            text = "${pagerState.currentPage + 1} / ${images.size}",
                            style = MochyTheme.typography.metaMono,
                            color = tokens.ink,
                            tabularNums = true,
                        )
                    }
                    if (currentItem.title.isNotBlank()) {
                        MochyText(
                            text = currentItem.title,
                            style = MochyTheme.typography.captionMedium,
                            color = tokens.ink2,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }

                MochyIconButton(
                    onClick = onDismiss,
                    contentDescription = "关闭图片预览",
                    size = MochyIconButtonSize.Md,
                    isIsland = true,
                ) {
                    MochyHugeicon(name = MochyIconName.X, tint = tokens.ink, size = 18.dp)
                }
            }

            val payloadBytes = currentItem.rawBytes
            Row(
                modifier = Modifier
                    .align(Alignment.BottomCenter)
                    .windowInsetsPadding(WindowInsets.navigationBars)
                    .padding(horizontal = 16.dp, vertical = 14.dp)
                    .popoverGlass(shape = CircleShape, elevation = MochyElevation.Elev2)
                    .padding(horizontal = 8.dp, vertical = 4.dp),
                horizontalArrangement = Arrangement.spacedBy(4.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyIconButton(
                    onClick = {
                        val bytes = payloadBytes ?: return@MochyIconButton
                        scope.launch {
                            val result = withContext(Dispatchers.IO) {
                                MediaShareSaver.saveImageToGallery(
                                    context = context,
                                    bytes = bytes,
                                    displayName = currentItem.title.ifBlank { "mochy_${currentItem.id}" },
                                    mimeType = currentItem.mimeType,
                                )
                            }
                            if (result.isSuccess) {
                                savedNotice = true
                                tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                            }
                            onSaveFeedback?.invoke(result)
                        }
                    },
                    contentDescription = "保存到相册",
                    enabled = payloadBytes != null,
                    size = MochyIconButtonSize.Md,
                ) {
                    MochyHugeicon(
                        name = if (savedNotice) MochyIconName.Check else MochyIconName.Download,
                        tint = if (savedNotice) tokens.okInk else tokens.ink,
                        size = 18.dp,
                    )
                }

                MochyIconButton(
                    onClick = {
                        val bytes = payloadBytes ?: return@MochyIconButton
                        val result = MediaShareSaver.shareImage(
                            context = context,
                            bytes = bytes,
                            displayName = currentItem.title.ifBlank { "mochy_${currentItem.id}" },
                            mimeType = currentItem.mimeType,
                        )
                        onShareFeedback?.invoke(result)
                    },
                    contentDescription = "分享图片",
                    enabled = payloadBytes != null,
                    size = MochyIconButtonSize.Md,
                ) {
                    MochyHugeicon(name = MochyIconName.Share2, tint = tokens.ink, size = 18.dp)
                }

                if (onUseAsReference != null && currentItem.canUseAsReference) {
                    MochyButton(
                        text = "引作参考图",
                        onClick = {
                            tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                            onUseAsReference(currentItem)
                        },
                        variant = MochyButtonVariant.Quiet,
                        size = MochyButtonSize.Sm,
                        leadingIcon = {
                            MochyHugeicon(
                                name = MochyIconName.ImagePlus,
                                tint = tokens.accentInk,
                                size = 15.dp,
                            )
                        },
                    )
                }
            }
        }
    }
}
