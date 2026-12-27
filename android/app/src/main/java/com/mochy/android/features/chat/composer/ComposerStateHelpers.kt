package com.mochy.android.features.chat.composer

import java.io.IOException
import java.io.InputStream
import java.io.OutputStream
import java.util.concurrent.atomic.AtomicBoolean

internal const val COMPOSER_MAX_DRAFT_IMAGES: Int = 4
internal const val COMPOSER_MAX_PASTE_IMAGE_BYTES: Long = 25L * 1024L * 1024L
internal const val COMPOSER_TIGHT_HEIGHT_MAX_DP: Float = 240f
internal const val COMPOSER_CONSTRAINED_HEIGHT_MAX_DP: Float = 480f
private const val PASTE_COPY_BUFFER_BYTES: Int = 16 * 1024
private const val MAX_TRACKED_ECHOES: Int = 32

/**
 * Activates tight-height layout (compact chrome plus bounded scrollable auxiliary stack above an
 * unweighted input + toolbar row) whenever available composer height or remaining viewport above
 * IME is `<= 240dp`.
 */
internal fun isComposerTightHeight(
    maxHeightDp: Float,
    imeBottomDp: Float,
    windowHeightDp: Float,
): Boolean = maxHeightDp <= COMPOSER_TIGHT_HEIGHT_MAX_DP ||
    (imeBottomDp > 0f && (windowHeightDp - imeBottomDp) <= COMPOSER_TIGHT_HEIGHT_MAX_DP)

/**
 * Places queued turns, dock status, and attachments into a height-bounded scrollable upper region
 * whenever available viewport height is constrained (bounded tabletop lower pane, tight height
 * `<= 240dp`, open IME, or short landscape/split viewport `<= 480dp`), guaranteeing the composer
 * input editor and Send/Stop toolbar are never pushed off-screen.
 */
internal fun shouldUseBoundedComposerAuxScroll(
    maxHeightDp: Float,
    imeBottomDp: Float,
    windowHeightDp: Float,
    isBoundedTabletopLower: Boolean,
): Boolean {
    if (isBoundedTabletopLower || isComposerTightHeight(maxHeightDp, imeBottomDp, windowHeightDp)) return true
    if (imeBottomDp > 0f) return true
    val effectiveAvailableDp = resolveEffectiveComposerViewportHeightDp(maxHeightDp, imeBottomDp, windowHeightDp)
    return effectiveAvailableDp in 1f..COMPOSER_CONSTRAINED_HEIGHT_MAX_DP
}

/**
 * Computes the vertical ceiling (in dp) for the scrollable composer auxiliary strip (queued turns,
 * dock status, attachments) so growing queue/attachment stacks always scroll internally before
 * crowding out the message editor and toolbar.
 */
internal fun resolveComposerAuxMaxHeightDp(
    maxHeightDp: Float,
    imeBottomDp: Float,
    windowHeightDp: Float,
    isBoundedTabletopLower: Boolean,
): Float {
    val effectiveAvailableDp = resolveEffectiveComposerViewportHeightDp(maxHeightDp, imeBottomDp, windowHeightDp)
    if (isComposerTightHeight(maxHeightDp, imeBottomDp, windowHeightDp)) {
        return (effectiveAvailableDp * 0.28f).coerceIn(56f, 80f)
    }
    if (isBoundedTabletopLower || imeBottomDp > 0f || effectiveAvailableDp <= COMPOSER_CONSTRAINED_HEIGHT_MAX_DP) {
        return (effectiveAvailableDp * 0.34f).coerceIn(56f, 160f)
    }
    return (effectiveAvailableDp * 0.38f).coerceIn(96f, 220f)
}

private fun resolveEffectiveComposerViewportHeightDp(
    maxHeightDp: Float,
    imeBottomDp: Float,
    windowHeightDp: Float,
): Float {
    val viewportRemainingDp = (windowHeightDp - imeBottomDp).coerceAtLeast(0f)
    return when {
        maxHeightDp.isFinite() && maxHeightDp > 0f && viewportRemainingDp > 0f -> minOf(maxHeightDp, viewportRemainingDp)
        maxHeightDp.isFinite() && maxHeightDp > 0f -> maxHeightDp
        else -> viewportRemainingDp
    }
}

internal class PasteSizeLimitExceededException(val maxBytes: Long) :
    IOException("Pasted image exceeds maximum size of $maxBytes bytes")

/**
 * Copies [input] to [output], throwing [PasteSizeLimitExceededException] as soon as the byte
 * count exceeds [maxBytes]. Returns total bytes copied.
 */
internal fun copyStreamWithLimit(
    input: InputStream,
    output: OutputStream,
    maxBytes: Long = COMPOSER_MAX_PASTE_IMAGE_BYTES,
): Long {
    val buffer = ByteArray(PASTE_COPY_BUFFER_BYTES)
    var total = 0L
    while (true) {
        val read = input.read(buffer)
        if (read <= 0) break
        total += read
        if (total > maxBytes) {
            throw PasteSizeLimitExceededException(maxBytes)
        }
        output.write(buffer, 0, read)
    }
    return total
}

/**
 * Outcome of deciding how an incoming Store `draft.text` update interacts with the live editor.
 */
internal enum class ExternalDraftSyncDecision {
    IGNORE_STALE_ECHO,
    DEFER_FOR_COMPOSITION,
    APPLY_NOW,
}

/**
 * Tracks unacknowledged local text emissions and any external draft mutation deferred while an
 * IME composition span is active, so stale Store StateFlow echoes never clobber marked CJK text
 * or jump the cursor.
 */
internal class ComposerDraftSyncTracker {
    private data class PendingSubmissionClear(
        val submittedText: String,
        val submittedVersion: Long,
    )

    private val unackedLocalTexts = ArrayDeque<String>()
    private var lastSyncedDraftText: String = ""
    private var deferredAppendDelta: String? = null
    private var deferredEditorText: String? = null
    private var pendingSubmission: PendingSubmissionClear? = null

    var deferredExternalText: String? = null
        private set

    fun reset() {
        unackedLocalTexts.clear()
        lastSyncedDraftText = ""
        deferredExternalText = null
        deferredAppendDelta = null
        deferredEditorText = null
        pendingSubmission = null
    }

    fun onSubmissionStarted(submittedText: String, submittedVersion: Long = 0L) {
        pendingSubmission = PendingSubmissionClear(
            submittedText = submittedText,
            submittedVersion = submittedVersion,
        )
    }

    fun onLocalTextChanged(newText: String) {
        if (unackedLocalTexts.lastOrNull() != newText) {
            unackedLocalTexts.addLast(newText)
            if (unackedLocalTexts.size > MAX_TRACKED_ECHOES) {
                unackedLocalTexts.removeFirst()
            }
        }
    }

    fun onExternalDraftObserved(
        draftText: String,
        editorText: String,
        hasActiveComposition: Boolean,
        isExplicitClear: Boolean = false,
        draftVersion: Long = 0L,
    ): ExternalDraftSyncDecision {
        val pending = pendingSubmission
        val isPostSubmitVersion = pending != null &&
            (draftVersion > pending.submittedVersion || (draftVersion == 0L && pending.submittedVersion == 0L))
        if (pending != null && draftText.isNotEmpty() && draftVersion > pending.submittedVersion) {
            pendingSubmission = null
        }
        val matchesPendingClear = pending != null &&
            draftText.isEmpty() &&
            isPostSubmitVersion &&
            editorText == pending.submittedText &&
            !hasActiveComposition
        if (pending != null && draftText.isEmpty() && isPostSubmitVersion && !matchesPendingClear && !isExplicitClear) {
            pendingSubmission = null
            return ExternalDraftSyncDecision.IGNORE_STALE_ECHO
        }
        if (matchesPendingClear || (draftText.isEmpty() && isExplicitClear)) {
            pendingSubmission = null
            lastSyncedDraftText = ""
            deferredExternalText = null
            deferredAppendDelta = null
            deferredEditorText = null
            unackedLocalTexts.clear()
            return if (editorText.isEmpty()) {
                ExternalDraftSyncDecision.IGNORE_STALE_ECHO
            } else {
                ExternalDraftSyncDecision.APPLY_NOW
            }
        }
        val ackIndex = unackedLocalTexts.indexOf(draftText)
        if (ackIndex >= 0) {
            repeat(ackIndex + 1) { unackedLocalTexts.removeFirst() }
            lastSyncedDraftText = draftText
            return ExternalDraftSyncDecision.IGNORE_STALE_ECHO
        }
        if (draftText == editorText) {
            lastSyncedDraftText = draftText
            deferredExternalText = null
            deferredAppendDelta = null
            deferredEditorText = null
            return ExternalDraftSyncDecision.IGNORE_STALE_ECHO
        }
        if (hasActiveComposition) {
            val delta = if (lastSyncedDraftText.isNotEmpty() && draftText.startsWith(lastSyncedDraftText)) {
                draftText.removePrefix(lastSyncedDraftText)
            } else {
                null
            }
            deferredAppendDelta = delta
            deferredEditorText = if (delta == null) editorText else null
            deferredExternalText = draftText
            return ExternalDraftSyncDecision.DEFER_FOR_COMPOSITION
        }
        lastSyncedDraftText = draftText
        deferredExternalText = null
        deferredAppendDelta = null
        deferredEditorText = null
        unackedLocalTexts.clear()
        return ExternalDraftSyncDecision.APPLY_NOW
    }

    fun consumeDeferredIfReady(
        editorText: String,
        hasActiveComposition: Boolean,
    ): String? {
        if (hasActiveComposition) return null
        val pending = deferredExternalText ?: return null
        val delta = deferredAppendDelta
        val editorAtDeferral = deferredEditorText
        deferredExternalText = null
        deferredAppendDelta = null
        deferredEditorText = null
        if (delta == null && editorAtDeferral != null && editorText != editorAtDeferral) {
            return null
        }
        unackedLocalTexts.clear()
        val resolved = if (delta != null) editorText + delta else pending
        lastSyncedDraftText = resolved
        return if (resolved != editorText) resolved else null
    }
}

/**
 * Keeps a stable composer slot id across the first-send adoption of a new draft (`null`) into its
 * created server `branchId`, so `TextFieldState` and active CJK IME composition survive mid-typing
 * adoption while distinct branch switches still allocate a fresh editor slot.
 */
internal class ComposerDraftSlotTracker(initialBranchId: String?) {
    private var lastBranchId: String? = normalize(initialBranchId)

    var slotId: Int = 0
        private set

    fun resolveSlotId(branchId: String?): Int {
        val normalized = normalize(branchId)
        if (normalized != lastBranchId) {
            val isFirstSendAdoption = lastBranchId == null && normalized != null
            if (!isFirstSendAdoption) {
                slotId++
            }
            lastBranchId = normalized
        }
        return slotId
    }

    private fun normalize(raw: String?): String? = raw?.trim()?.takeIf { it.isNotEmpty() }
}

/**
 * Reserves clipboard paste image slots atomically before async IO copies start so rapid
 * double-pastes never exceed the active model's image limit.
 */
internal class PasteImageSlotTracker {
    private val lock = Any()
    private var inFlightReserved: Int = 0
    private val pendingCommitIds = HashSet<String>()

    fun tryReserve(remainingInDraft: Int): Boolean = synchronized(lock) {
        if (remainingInDraft - inFlightReserved - pendingCommitIds.size <= 0) {
            false
        } else {
            inFlightReserved++
            true
        }
    }

    fun markCommitted(attachmentId: String) = synchronized(lock) {
        inFlightReserved = (inFlightReserved - 1).coerceAtLeast(0)
        pendingCommitIds.add(attachmentId)
    }

    fun release(count: Int = 1) = synchronized(lock) {
        inFlightReserved = (inFlightReserved - count.coerceAtLeast(0)).coerceAtLeast(0)
    }

    fun reconcile(currentDraftAttachmentIds: Set<String>) = synchronized(lock) {
        pendingCommitIds.removeAll(currentDraftAttachmentIds)
    }

    fun clearPendingCommits() = synchronized(lock) {
        pendingCommitIds.clear()
    }
}

/**
 * Snapshot of submission-relevant state used by [ComposerSendGuard] to release strictly on real
 * draft/submission transitions rather than a blind timer or error-string equality.
 */
internal data class SendGuardSnapshot(
    val branchKey: String,
    val draftVersion: Long = 0L,
    val text: String,
    val attachmentIds: List<String>,
    val quotedSpaceRefs: List<String>,
    val quotedMessagePreview: String?,
    val queuedCount: Int,
    val isStreaming: Boolean,
    val sendResultSeq: Long = 0L,
    val sendInFlight: Boolean = false,
)

/**
 * Double-tap send guard that stays locked until the draft clears, changes, switches branch,
 * enqueues/starts streaming, emits a new completion token, finishes an observed in-flight send,
 * or the composer disposes.
 */
internal class ComposerSendGuard {
    private val dispatching = AtomicBoolean(false)

    @Volatile
    private var acquiredSnapshot: SendGuardSnapshot? = null

    @Volatile
    private var observedInFlight: Boolean = false

    val isLocked: Boolean
        get() = dispatching.get()

    fun tryAcquire(snapshot: SendGuardSnapshot): Boolean {
        if (!dispatching.compareAndSet(false, true)) return false
        acquiredSnapshot = snapshot
        observedInFlight = snapshot.sendInFlight
        return true
    }

    fun shouldRelease(
        current: SendGuardSnapshot,
        hasSendableContent: Boolean,
    ): Boolean {
        if (!dispatching.get()) return false
        val acquired = acquiredSnapshot ?: return true
        if (current.sendInFlight) {
            observedInFlight = true
        }
        val sendFinished = observedInFlight && !current.sendInFlight
        return !hasSendableContent ||
            current.branchKey != acquired.branchKey ||
            current.draftVersion != acquired.draftVersion ||
            current.queuedCount > acquired.queuedCount ||
            (!acquired.isStreaming && current.isStreaming) ||
            current.sendResultSeq != acquired.sendResultSeq ||
            sendFinished ||
            current.text != acquired.text ||
            current.attachmentIds != acquired.attachmentIds ||
            current.quotedSpaceRefs != acquired.quotedSpaceRefs ||
            current.quotedMessagePreview != acquired.quotedMessagePreview
    }

    fun release() {
        acquiredSnapshot = null
        observedInFlight = false
        dispatching.set(false)
    }
}
