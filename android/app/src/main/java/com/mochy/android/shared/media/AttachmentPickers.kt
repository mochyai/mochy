package com.mochy.android.shared.media

import android.content.ActivityNotFoundException
import android.content.Context
import android.net.Uri
import android.util.Log
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalContext
import androidx.core.content.FileProvider
import java.io.File
import java.io.IOException
import java.util.UUID

private const val TAG = "AttachmentPickers"

class VisualMediaPickerHandle internal constructor(
    private val launchBlock: () -> Unit,
) {
    fun launch() = launchBlock()
}

class CameraCaptureHandle internal constructor(
    private val launchBlock: () -> Unit,
) {
    fun launch() = launchBlock()
}

class DocumentPickerHandle internal constructor(
    private val launchBlock: (Array<String>) -> Unit,
) {
    fun launch(mimeTypes: Array<String> = arrayOf("*/*")) = launchBlock(mimeTypes)
}

/**
 * Zero-permission Android Photo Picker hook wrapping `PickMultipleVisualMedia` (for `maxItems > 1`)
 * and `PickVisualMedia` (for `maxItems == 1`) so remaining-slot limits never throw.
 */
@Composable
fun rememberVisualMediaPicker(
    maxItems: Int = 9,
    mediaType: ActivityResultContracts.PickVisualMedia.VisualMediaType =
        ActivityResultContracts.PickVisualMedia.ImageOnly,
    onPicked: (List<PickedLocalAttachment>) -> Unit,
    onError: (String) -> Unit = {},
): VisualMediaPickerHandle {
    val context = LocalContext.current
    val currentMaxItems by rememberUpdatedState(maxItems.coerceAtLeast(1))
    val currentOnPicked by rememberUpdatedState(onPicked)
    val currentOnError by rememberUpdatedState(onError)

    val multiLauncher = rememberLauncherForActivityResult(
        contract = ActivityResultContracts.PickMultipleVisualMedia(maxItems.coerceAtLeast(2)),
    ) { uris ->
        if (uris.isEmpty()) return@rememberLauncherForActivityResult
        deliverResolvedAttachments(
            context = context,
            uris = uris.take(currentMaxItems),
            fallbackPrefix = "image",
            onPicked = currentOnPicked,
            onError = currentOnError,
        )
    }

    val singleLauncher = rememberLauncherForActivityResult(
        contract = ActivityResultContracts.PickVisualMedia(),
    ) { uri ->
        if (uri == null) return@rememberLauncherForActivityResult
        deliverResolvedAttachments(
            context = context,
            uris = listOf(uri),
            fallbackPrefix = "image",
            onPicked = currentOnPicked,
            onError = currentOnError,
        )
    }

    return remember(multiLauncher, singleLauncher, mediaType) {
        VisualMediaPickerHandle {
            try {
                val request = PickVisualMediaRequest(mediaType)
                if (currentMaxItems <= 1) {
                    singleLauncher.launch(request)
                } else {
                    multiLauncher.launch(request)
                }
            } catch (e: ActivityNotFoundException) {
                Log.w(TAG, "Photo picker activity unavailable", e)
                currentOnError("当前设备不支持系统相册选择器")
            } catch (e: IllegalArgumentException) {
                Log.w(TAG, "Invalid photo picker configuration", e)
                currentOnError("无法打开相册选择器")
            }
        }
    }
}

/**
 * Camera capture hook backed by `ActivityResultContracts.TakePicture` and a private `FileProvider`
 * capture file under `cacheDir/camera_captures/`.
 */
@Composable
fun rememberCameraCapturePicker(
    onCaptured: (PickedLocalAttachment) -> Unit,
    onError: (String) -> Unit = {},
): CameraCaptureHandle {
    val context = LocalContext.current
    val currentOnCaptured by rememberUpdatedState(onCaptured)
    val currentOnError by rememberUpdatedState(onError)
    var pendingCapture by remember { mutableStateOf<Pair<File, Uri>?>(null) }

    val launcher = rememberLauncherForActivityResult(
        contract = ActivityResultContracts.TakePicture(),
    ) { succeeded ->
        val pending = pendingCapture
        pendingCapture = null
        if (pending == null) return@rememberLauncherForActivityResult
        val (file, uri) = pending
        if (!succeeded) {
            if (file.exists() && !file.delete()) {
                Log.w(TAG, "Failed to remove canceled capture temp file: ${file.name}")
            }
            return@rememberLauncherForActivityResult
        }
        resolveLocalAttachment(context, uri, fallbackName = file.name)
            .onSuccess { attachment ->
                val resolved = if (attachment.sizeBytes <= 0L && file.exists()) {
                    attachment.copy(sizeBytes = file.length())
                } else {
                    attachment
                }
                currentOnCaptured(resolved)
            }
            .onFailure { err ->
                Log.w(TAG, "Failed to resolve captured photo metadata", err)
                currentOnError("无法读取拍摄的照片")
            }
    }

    return remember(context, launcher) {
        CameraCaptureHandle {
            createTempCaptureUri(context)
                .onSuccess { pair ->
                    pendingCapture = pair
                    try {
                        launcher.launch(pair.second)
                    } catch (e: ActivityNotFoundException) {
                        pendingCapture = null
                        if (pair.first.exists() && !pair.first.delete()) {
                            Log.w(TAG, "Failed to delete temp file after missing camera", e)
                        }
                        Log.w(TAG, "No camera activity found", e)
                        currentOnError("未找到可用的系统相机应用")
                    }
                }
                .onFailure { err ->
                    Log.w(TAG, "Failed to allocate FileProvider camera capture URI", err)
                    currentOnError("无法创建拍照缓存文件")
                }
        }
    }
}

/**
 * Storage Access Framework (SAF) multi-document picker wrapping `OpenMultipleDocuments`.
 */
@Composable
fun rememberDocumentPicker(
    onPicked: (List<PickedLocalAttachment>) -> Unit,
    onError: (String) -> Unit = {},
): DocumentPickerHandle {
    val context = LocalContext.current
    val currentOnPicked by rememberUpdatedState(onPicked)
    val currentOnError by rememberUpdatedState(onError)

    val launcher = rememberLauncherForActivityResult(
        contract = ActivityResultContracts.OpenMultipleDocuments(),
    ) { uris ->
        if (uris.isEmpty()) return@rememberLauncherForActivityResult
        deliverResolvedAttachments(
            context = context,
            uris = uris,
            fallbackPrefix = "document",
            onPicked = currentOnPicked,
            onError = currentOnError,
        )
    }

    return remember(context, launcher) {
        DocumentPickerHandle { mimeTypes ->
            try {
                launcher.launch(if (mimeTypes.isEmpty()) arrayOf("*/*") else mimeTypes)
            } catch (e: ActivityNotFoundException) {
                Log.w(TAG, "Document picker activity unavailable", e)
                currentOnError("未找到可用的系统文件选择器")
            }
        }
    }
}

private fun deliverResolvedAttachments(
    context: Context,
    uris: List<Uri>,
    fallbackPrefix: String,
    onPicked: (List<PickedLocalAttachment>) -> Unit,
    onError: (String) -> Unit,
) {
    val resolved = ArrayList<PickedLocalAttachment>(uris.size)
    var failedCount = 0
    uris.forEachIndexed { index, uri ->
        resolveLocalAttachment(context, uri, fallbackName = "${fallbackPrefix}_${index + 1}")
            .onSuccess { resolved += it }
            .onFailure { failedCount++ }
    }
    if (resolved.isNotEmpty()) {
        onPicked(resolved)
    }
    if (failedCount > 0) {
        onError("有 $failedCount 个文件无法读取")
    }
}

private fun createTempCaptureUri(context: Context): Result<Pair<File, Uri>> = try {
    val captureDir = File(context.cacheDir, MediaShareSaver.CAMERA_CAPTURES_CACHE_DIR)
    if (!captureDir.exists() && !captureDir.mkdirs()) {
        Result.failure(IOException("Unable to create camera_captures cache directory"))
    } else {
        val file = File(captureDir, "capture_${UUID.randomUUID()}.jpg")
        val authority = "${context.packageName}${MediaShareSaver.FILE_PROVIDER_AUTHORITY_SUFFIX}"
        val uri = FileProvider.getUriForFile(context, authority, file)
        Result.success(file to uri)
    }
} catch (e: IllegalArgumentException) {
    Result.failure(e)
} catch (e: IOException) {
    Result.failure(e)
}
