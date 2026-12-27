package com.mochy.android.domain.session

import java.time.OffsetDateTime
import java.time.ZoneId
import kotlinx.serialization.json.Json
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class MonitorScheduleTest {
    private val shanghai = ZoneId.of("Asia/Shanghai")
    private val json = Json { ignoreUnknownKeys = true }

    @Test
    fun fiveFieldCronParserValidatesStandardRangesStepsListsAndAliases() {
        val weekdayMorning = MonitorSchedule.parseCron("30 9 * * 1-5")
        assertNotNull(weekdayMorning)
        assertEquals(setOf(30), weekdayMorning?.minutes)
        assertEquals(setOf(9), weekdayMorning?.hours)
        assertEquals(setOf(1, 2, 3, 4, 5), weekdayMorning?.daysOfWeek)

        val stepped = MonitorSchedule.parseCron("*/15 0,12 1,15 JAN-JUN SUN,7")
        assertNotNull(stepped)
        assertEquals(setOf(0, 15, 30, 45), stepped?.minutes)
        assertEquals(setOf(0, 12), stepped?.hours)
        assertEquals(setOf(0), stepped?.daysOfWeek)

        assertNull(MonitorSchedule.parseCron("* * * *"))
        assertNull(MonitorSchedule.parseCron("60 9 * * *"))
        assertNull(MonitorSchedule.parseCron("0 24 * * *"))
        assertNull(MonitorSchedule.parseCron("0 9 0 * *"))
        assertNull(MonitorSchedule.parseCron("*/0 9 * * *"))
    }

    @Test
    fun computeNextCronFireMsAdvancesToExactMatchingMinuteInTimeZone() {
        val after = OffsetDateTime.parse("2026-12-04T10:15:00+08:00").toInstant().toEpochMilli() // Friday
        // Weekday 09:00 rule after Friday 10:15 must jump over weekend to Monday 2026-12-07 09:00+08:00.
        val nextMonday = MonitorSchedule.computeNextCronFireMs("0 9 * * 1-5", after, shanghai)
        val expectedMonday = OffsetDateTime.parse("2026-12-07T09:00:00+08:00").toInstant().toEpochMilli()
        assertEquals(expectedMonday, nextMonday)
    }

    @Test
    fun intervalSteppingCapAtExpiryAndChineseScheduleFormattingMatchWeb() {
        val now = OffsetDateTime.parse("2026-12-05T14:25:00+08:00").toInstant().toEpochMilli()
        // Quiet checks were not pushed: stored next_at was 14:02, interval is 10m -> next visible beat is 14:32!
        val intervalMonitor = MonitorRecord(
            id = "mon-1",
            description = "Check build",
            intervalMs = 600_000L,
            nextAt = "2026-12-05T14:02:00+08:00",
            expiresAt = "2026-12-05T16:00:00+08:00",
        )
        assertEquals(
            "每 10 分钟 · 下次 14:32",
            MonitorSchedule.formatScheduleSummary(intervalMonitor, now, shanghai),
        )

        // Past expiry collapses to 检查中.
        val expiredInterval = intervalMonitor.copy(expiresAt = "2026-12-05T14:20:00+08:00")
        assertEquals(
            "每 10 分钟 · 检查中",
            MonitorSchedule.formatScheduleSummary(expiredInterval, now, shanghai),
        )

        // Daily cron with foreign timezone appends timezone suffix.
        val cronMonitor = MonitorRecord(
            id = "mon-2",
            cron = "0 9 * * *",
            timeZone = "America/New_York",
            nextAt = "2026-12-06T09:00:00+08:00",
            expiresAt = "2026-12-31T00:00:00+08:00",
        )
        assertEquals(
            "每天 09:00（America/New_York） · 下次 12月6日 09:00",
            MonitorSchedule.formatScheduleSummary(cronMonitor, now, shanghai),
        )

        // Stream monitor has no next-fire tail.
        val streamMonitor = MonitorRecord(id = "mon-3", stream = true)
        assertEquals("持续运行", MonitorSchedule.formatScheduleSummary(streamMonitor, now, shanghai))
        assertEquals("检查连续失败", MonitorTerminalReason.CHECK_FAILING.chineseLabel)
    }

    @Test
    fun displayPreferencesPreserveDesktopPassthroughFieldsAndUsageAggregatesSevenColumns() {
        val rawWebPrefs = """
            {
              "theme": "dark",
              "lightStyle": "classic",
              "accentPreset": "pine",
              "conversationPeek": false,
              "fileInspectorStyle": "tapered",
              "mergeToolCalls": true,
              "hapticsEnabled": false
            }
        """.trimIndent()
        val decoded = json.decodeFromString<DisplayPreferences>(rawWebPrefs)
        assertEquals(ThemeMode.DARK, decoded.themeMode)
        assertEquals(LightStyle.CLASSIC, decoded.lightStyle)
        assertFalse(decoded.conversationPeek)
        assertEquals(FileInspectorStyle.TAPERED, decoded.fileInspectorStyle)
        assertTrue(decoded.mergeToolCalls)
        assertFalse(decoded.hapticsEnabled)

        val encoded = json.encodeToString(DisplayPreferences.serializer(), decoded)
        assertTrue(encoded.contains("\"conversationPeek\":false"))
        assertTrue(encoded.contains("\"fileInspectorStyle\":\"tapered\""))

        val (snapped, didSnap) = ThinkingLadderRules.snapToSweetSpotIfClose(
            candidateTokens = 158_000,
            contextWindow = 200_000,
            sweetSpotTokens = 160_000,
        )
        assertTrue(didSnap)
        assertEquals(160_000, snapped)

        val report = UsageSummaryReport(
            rows = listOf(
                UsageRow(userSub = "u1", userName = "Alice", modelId = "m1", callCount = 3, inputTokens = 1000, outputTokens = 500, estimatedCostUsd = 0.02, failedCount = 0),
                UsageRow(userSub = "u1", userName = "Alice", modelId = "m2", callCount = 2, inputTokens = 400, outputTokens = 100, estimatedCostUsd = 0.01, failedCount = 1),
                UsageRow(userSub = "u2", userName = "Bob", modelId = "m1", callCount = 1, inputTokens = 600, outputTokens = 200, estimatedCostUsd = 0.015, failedCount = 0),
            ),
        )
        val byModel = report.aggregateByModel()
        assertEquals("m1", byModel.first().modelId)
        assertEquals(2300L, byModel.first().effectiveTotalTokens)
        assertEquals(4L, byModel.first().callCount)

        val byUser = report.aggregateByUser()
        assertEquals("Alice", byUser.first().userName)
        assertEquals(2000L, byUser.first().subtotal.effectiveTotalTokens)
        assertEquals(1L, byUser.first().subtotal.failedCount)
    }
}
