package com.mochy.android.app

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.graphics.drawable.Icon
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.util.Log
import androidx.annotation.RequiresApi
import com.mochy.android.R
import com.mochy.android.domain.workspace.LiveRunNotificationPhase
import com.mochy.android.domain.workspace.LiveRunNotificationState
import com.mochy.android.domain.workspace.PushDeepLinkPayload
import java.util.Collections

/**
 * Android 16 (API 36) `Notification.ProgressStyle` Live Updates coordinator with API 35 ongoing
 * chronometer progress fallback, `mochy://branch/{branchId}` deep-link routing, and active-branch
 * foreground banner suppression (`LU-02`, `LU-03`, `LU-04`).
 */
class LiveRunNotificationCoordinator(
    context: Context,
    private val clockMs: () -> Long = System::currentTimeMillis,
) {
    private val appContext: Context = context.applicationContext
    private val notificationManager: NotificationManager? =
        appContext.getSystemService(NotificationManager::class.java)

    private val activeNotificationIds: MutableSet<Int> =
        Collections.synchronizedSet(LinkedHashSet())

    @Volatile
    private var notificationsEnabled: Boolean = true

    @Volatile
    private var channelsRegistered: Boolean = false

    fun setNotificationsEnabled(enabled: Boolean) {
        notificationsEnabled = enabled
        if (!enabled) {
            endAll()
        }
    }

    fun ensureChannelsCreated() {
        if (channelsRegistered) return
        val manager = notificationManager ?: return
        val liveChannel = NotificationChannel(
            LiveRunNotificationPolicy.CHANNEL_LIVE_RUNS,
            "Agent 实时运行进度",
            NotificationManager.IMPORTANCE_DEFAULT,
        ).apply {
            description = "显示 Agent 思考、工具调用与回复生成的实时进度"
            setSound(null, null)
            enableVibration(false)
            setShowBadge(false)
        }
        val alertChannel = NotificationChannel(
            LiveRunNotificationPolicy.CHANNEL_RUN_ALERTS,
            "提问待回复与运行完成提醒",
            NotificationManager.IMPORTANCE_HIGH,
        ).apply {
            description = "当 Agent 等待确认或在后台完成任务时提醒"
        }
        manager.createNotificationChannel(liveChannel)
        manager.createNotificationChannel(alertChannel)
        channelsRegistered = true
    }

    fun updateFromRun(
        state: LiveRunNotificationState,
        isAppInForeground: Boolean,
        activeForegroundBranchId: String?,
        isOverlayBlockingChat: Boolean = false,
    ) {
        if (!notificationsEnabled || state.branchId.isBlank()) return
        val manager = notificationManager ?: return
        ensureChannelsCreated()

        val liveId = LiveRunNotificationPolicy.notificationIdForBranch(state.branchId)
        val alertId = LiveRunNotificationPolicy.alertNotificationIdForBranch(state.branchId)

        if (LiveRunNotificationPolicy.shouldCancelNotification(state.phase, state.isSubagentBranch)) {
            cancelSafely(manager, liveId)
            cancelSafely(manager, alertId)
            return
        }

        val spec = LiveRunNotificationPolicy.computeProgressSpec(state)
        if (LiveRunNotificationPolicy.shouldPostOngoingLiveUpdate(state)) {
            val liveNotification = buildProgressNotification(
                channelId = LiveRunNotificationPolicy.CHANNEL_LIVE_RUNS,
                state = state,
                spec = spec,
                manager = manager,
                onlyAlertOnce = true,
            )
            notifySafely(manager, liveId, liveNotification)
        } else {
            cancelSafely(manager, liveId)
        }

        if (LiveRunNotificationPolicy.shouldPostAlert(
                state = state,
                isAppInForeground = isAppInForeground,
                activeForegroundBranchId = activeForegroundBranchId,
                isOverlayBlockingChat = isOverlayBlockingChat,
            )
        ) {
            val alertNotification = buildProgressNotification(
                channelId = LiveRunNotificationPolicy.CHANNEL_RUN_ALERTS,
                state = state,
                spec = spec,
                manager = manager,
                onlyAlertOnce = false,
            )
            notifySafely(manager, alertId, alertNotification)
        }
    }

    fun postPushAlert(
        payload: PushDeepLinkPayload,
        title: String,
        body: String,
        isAppInForeground: Boolean,
        activeForegroundBranchId: String?,
        isOverlayBlockingChat: Boolean = false,
    ): Boolean {
        if (!notificationsEnabled) return false
        if (!LiveRunNotificationPolicy.shouldPostPushAlert(
                payload = payload,
                isAppInForeground = isAppInForeground,
                activeForegroundBranchId = activeForegroundBranchId,
                isOverlayBlockingChat = isOverlayBlockingChat,
            )
        ) {
            return false
        }
        val manager = notificationManager ?: return false
        ensureChannelsCreated()

        val alertId = LiveRunNotificationPolicy.alertNotificationIdForBranch(payload.branchId)
        val pendingIntent = buildBranchPendingIntent(payload.branchId)
        val notification = Notification.Builder(appContext, LiveRunNotificationPolicy.CHANNEL_RUN_ALERTS)
            .setSmallIcon(R.drawable.ic_stat_mochy_agent)
            .setContentTitle(title.ifBlank { "Mochy" })
            .setContentText(body.ifBlank { "轻点打开对话查看最新进展" })
            .setContentIntent(pendingIntent)
            .setAutoCancel(true)
            .setWhen(clockMs())
            .setShowWhen(true)
            .build()

        notifySafely(manager, alertId, notification)
        return true
    }

    fun cancelForBranch(branchId: String) {
        val manager = notificationManager ?: return
        cancelSafely(manager, LiveRunNotificationPolicy.notificationIdForBranch(branchId))
        cancelSafely(manager, LiveRunNotificationPolicy.alertNotificationIdForBranch(branchId))
    }

    fun endAll() {
        val manager = notificationManager ?: return
        val snapshot = synchronized(activeNotificationIds) { activeNotificationIds.toList() }
        for (id in snapshot) {
            cancelSafely(manager, id)
        }
        activeNotificationIds.clear()
    }

    private fun buildProgressNotification(
        channelId: String,
        state: LiveRunNotificationState,
        spec: LiveProgressSpec,
        manager: NotificationManager,
        onlyAlertOnce: Boolean,
    ): Notification {
        val pendingIntent = buildBranchPendingIntent(state.branchId)
        val builder = Notification.Builder(appContext, channelId)
            .setSmallIcon(R.drawable.ic_stat_mochy_agent)
            .setContentTitle(state.notificationTitle)
            .setContentText(state.notificationContentText)
            .setContentIntent(pendingIntent)
            .setOngoing(state.isOngoing)
            .setAutoCancel(!state.isOngoing)
            .setOnlyAlertOnce(onlyAlertOnce)
            .setWhen(state.startedAtEpochMs.takeIf { it > 0L } ?: clockMs())
            .setShowWhen(true)
            .setUsesChronometer(state.isOngoing)

        if (!state.isOngoing && state.startedAtEpochMs > 0L) {
            val elapsed = (clockMs() - state.startedAtEpochMs).coerceAtLeast(0L)
            builder.setSubText(LiveRunNotificationPolicy.formatElapsedDuration(elapsed))
        }

        if (state.phase == LiveRunNotificationPhase.WAITING_QUESTION) {
            val replyAction = Notification.Action.Builder(
                Icon.createWithResource(appContext, R.drawable.ic_stat_mochy_agent),
                "打开回复",
                pendingIntent,
            ).build()
            builder.addAction(replyAction)
        }

        if (Build.VERSION.SDK_INT >= 36) {
            applyAndroid16LiveUpdateStyle(builder, state, spec, manager)
        } else {
            builder.setProgress(100, spec.progressPercent, spec.indeterminate)
        }

        return builder.build()
    }

    @RequiresApi(36)
    private fun applyAndroid16LiveUpdateStyle(
        builder: Notification.Builder,
        state: LiveRunNotificationState,
        spec: LiveProgressSpec,
        manager: NotificationManager,
    ) {
        val progressStyle = Notification.ProgressStyle()
        if (spec.indeterminate) {
            progressStyle.setProgressIndeterminate(true)
            progressStyle.setStyledByProgress(false)
        } else {
            progressStyle.setProgress(spec.progressPercent)
            progressStyle.setProgressIndeterminate(false)
            progressStyle.setStyledByProgress(true)
        }
        for (segment in spec.segments) {
            progressStyle.addProgressSegment(
                Notification.ProgressStyle.Segment(segment.length).setColor(segment.colorArgb),
            )
        }
        builder.setStyle(progressStyle)

        val shortChip = state.shortCriticalChipText
        if (shortChip.isNotBlank()) {
            builder.setShortCriticalText(shortChip)
        }
        if (state.isOngoing && manager.canPostPromotedNotifications()) {
            val extras = Bundle().apply {
                putBoolean(EXTRA_REQUEST_PROMOTED_ONGOING, true)
            }
            builder.addExtras(extras)
        }
    }

    private fun buildBranchPendingIntent(branchId: String): PendingIntent {
        val deepLinkUri = Uri.parse(PushDeepLinkPayload(branchId = branchId).toDeepLinkUri())
        val intent = Intent(Intent.ACTION_VIEW, deepLinkUri).apply {
            setPackage(appContext.packageName)
            addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP)
        }
        return PendingIntent.getActivity(
            appContext,
            LiveRunNotificationPolicy.notificationIdForBranch(branchId),
            intent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
    }

    private fun notifySafely(
        manager: NotificationManager,
        id: Int,
        notification: Notification,
    ) {
        try {
            manager.notify(id, notification)
            activeNotificationIds.add(id)
        } catch (e: SecurityException) {
            Log.w(TAG, "POST_NOTIFICATIONS permission not granted; skipping notification $id", e)
        } catch (e: RuntimeException) {
            Log.w(TAG, "Failed posting notification $id", e)
        }
    }

    private fun cancelSafely(manager: NotificationManager, id: Int) {
        try {
            manager.cancel(id)
            activeNotificationIds.remove(id)
        } catch (e: RuntimeException) {
            Log.w(TAG, "Failed cancelling notification $id", e)
        }
    }

    companion object {
        private const val TAG = "LiveRunNotifCoord"
        private const val EXTRA_REQUEST_PROMOTED_ONGOING = "android.requestPromotedOngoing"
    }
}
