package com.mochy.android.domain.session

import java.time.DateTimeException
import java.time.Instant
import java.time.OffsetDateTime
import java.time.ZoneId
import java.time.ZonedDateTime
import java.time.format.DateTimeParseException
import java.time.temporal.ChronoUnit
import java.util.Locale
import kotlin.math.min

/**
 * Validated 5-field POSIX/Vixie cron schedule (`minute hour day-of-month month day-of-week`).
 */
data class ParsedCronSchedule(
    val rawExpression: String,
    val minutes: Set<Int>,
    val hours: Set<Int>,
    val daysOfMonth: Set<Int>,
    val months: Set<Int>,
    val daysOfWeek: Set<Int>,
    val domWildcard: Boolean,
    val dowWildcard: Boolean,
)

sealed interface NextFireEvaluation {
    data class ScheduledAt(val epochMs: Long) : NextFireEvaluation
    data object Checking : NextFireEvaluation
    data class Invalid(val reason: String) : NextFireEvaluation
}

/**
 * Pure 5-field cron & interval parser, next-fire calculator, and 1:1 Web-aligned Chinese schedule formatter
 * (`web/src/features/chat/utils/monitorSchedule.ts`).
 */
object MonitorSchedule {
    private val rfc3339Regex =
        Regex("""^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$""", RegexOption.IGNORE_CASE)

    private val monthAliases = mapOf(
        "JAN" to 1, "FEB" to 2, "MAR" to 3, "APR" to 4, "MAY" to 5, "JUN" to 6,
        "JUL" to 7, "AUG" to 8, "SEP" to 9, "OCT" to 10, "NOV" to 11, "DEC" to 12,
    )

    private val dowAliases = mapOf(
        "SUN" to 0, "MON" to 1, "TUE" to 2, "WED" to 3, "THU" to 4, "FRI" to 5, "SAT" to 6,
    )

    /**
     * Parses a standard 5-field cron expression (`M H DOM MON DOW`). Returns `null` if malformed.
     */
    fun parseCron(expression: String): ParsedCronSchedule? {
        val trimmed = expression.trim()
        val fields = trimmed.split(Regex("""\s+"""))
        if (fields.size != 5) return null

        val minutes = parseField(fields[0], minVal = 0, maxVal = 59) ?: return null
        val hours = parseField(fields[1], minVal = 0, maxVal = 23) ?: return null
        val dom = parseField(fields[2], minVal = 1, maxVal = 31) ?: return null
        val months = parseField(substituteAliases(fields[3], monthAliases), minVal = 1, maxVal = 12) ?: return null
        val rawDow = parseField(substituteAliases(fields[4], dowAliases), minVal = 0, maxVal = 7) ?: return null
        val normalizedDow = rawDow.mapTo(LinkedHashSet()) { if (it == 7) 0 else it }

        return ParsedCronSchedule(
            rawExpression = trimmed,
            minutes = minutes,
            hours = hours,
            daysOfMonth = dom,
            months = months,
            daysOfWeek = normalizedDow,
            domWildcard = fields[2] == "*",
            dowWildcard = fields[4] == "*",
        )
    }

    fun isValidCron(expression: String): Boolean = parseCron(expression) != null

    /**
     * Computes the next fire timestamp strictly after [afterEpochMs] in [zoneId] (searching up to 4 years).
     */
    fun computeNextCronFireMs(
        expression: String,
        afterEpochMs: Long,
        zoneId: ZoneId = ZoneId.systemDefault(),
    ): Long? {
        val cron = parseCron(expression) ?: return null
        var candidate = Instant.ofEpochMilli(afterEpochMs)
            .atZone(zoneId)
            .truncatedTo(ChronoUnit.MINUTES)
            .plusMinutes(1)
        val limitYear = candidate.year + 4

        while (candidate.year <= limitYear) {
            if (candidate.monthValue !in cron.months) {
                candidate = candidate.withDayOfMonth(1).withHour(0).withMinute(0).plusMonths(1)
                continue
            }
            if (!matchesDay(cron, candidate)) {
                candidate = candidate.withHour(0).withMinute(0).plusDays(1)
                continue
            }
            if (candidate.hour !in cron.hours) {
                candidate = candidate.withMinute(0).plusHours(1)
                continue
            }
            if (candidate.minute !in cron.minutes) {
                candidate = candidate.plusMinutes(1)
                continue
            }
            return candidate.toInstant().toEpochMilli()
        }
        return null
    }

    /**
     * Evaluates when [record] fires next, stepping quiet interval monitors forward by whole intervals
     * capped at `expiresAt` (`monitorNextFire` in `monitorSchedule.ts`).
     */
    fun evaluateNextFire(
        record: MonitorRecord,
        nowEpochMs: Long,
        fallbackZoneId: ZoneId = ZoneId.systemDefault(),
    ): NextFireEvaluation {
        if (record.stream) return NextFireEvaluation.Checking

        val storedNext = parseStrictRfc3339Ms(record.nextAt)
        val expiresMs = parseStrictRfc3339Ms(record.expiresAt)

        if (storedNext != null) {
            if (storedNext > nowEpochMs) {
                return NextFireEvaluation.ScheduledAt(storedNext)
            }
            val interval = record.intervalMs
            if (interval == null || interval <= 0L) {
                return NextFireEvaluation.Checking
            }
            val steps = ((nowEpochMs - storedNext) / interval) + 1L
            val nextBeat = storedNext + steps * interval
            val capped = if (expiresMs != null) min(nextBeat, expiresMs) else nextBeat
            return if (capped > nowEpochMs) {
                NextFireEvaluation.ScheduledAt(capped)
            } else {
                NextFireEvaluation.Checking
            }
        }

        val cronExpr = record.cron?.takeIf { it.isNotBlank() }
        if (cronExpr != null) {
            val zone = resolveZoneOrNull(record.timeZone) ?: fallbackZoneId
            val computed = computeNextCronFireMs(cronExpr, nowEpochMs, zone)
                ?: return NextFireEvaluation.Invalid("invalid cron expression: $cronExpr")
            if (expiresMs != null && computed > expiresMs) {
                return NextFireEvaluation.Checking
            }
            return NextFireEvaluation.ScheduledAt(computed)
        }

        return NextFireEvaluation.Invalid("missing next_at and cron schedule")
    }

    /**
     * Formats an interval in its largest whole unit (`10 分钟`, `2 小时`, `1 天`, `30 秒`).
     */
    fun formatIntervalChinese(intervalMs: Long): String {
        require(intervalMs > 0L) { "intervalMs must be positive, got $intervalMs" }
        return when {
            intervalMs % 86_400_000L == 0L -> "${intervalMs / 86_400_000L} 天"
            intervalMs % 3_600_000L == 0L -> "${intervalMs / 3_600_000L} 小时"
            intervalMs % 60_000L == 0L -> "${intervalMs / 60_000L} 分钟"
            else -> "${(intervalMs + 500L) / 1_000L} 秒"
        }
    }

    /**
     * Formats a cron rule into Chinese (`每天 09:00`, `工作日 09:00`, or raw rule) with timezone suffix when foreign.
     */
    fun formatCronCadence(
        rule: String,
        timeZone: String = "",
        localZoneId: ZoneId = ZoneId.systemDefault(),
    ): String {
        val parts = rule.trim().split(Regex("""\s+"""))
        val text = if (parts.size == 5) {
            val minNum = parts[0].toIntOrNull()?.takeIf { it in 0..59 && parts[0].length <= 2 }
            val hourNum = parts[1].toIntOrNull()?.takeIf { it in 0..23 && parts[1].length <= 2 }
            val dayPattern = "${parts[2]} ${parts[3]} ${parts[4]}"
            val namedPrefix = when (dayPattern) {
                "* * *" -> "每天"
                "* * 1-5" -> "工作日"
                else -> null
            }
            if (namedPrefix != null && minNum != null && hourNum != null) {
                "$namedPrefix ${pad2(hourNum)}:${pad2(minNum)}"
            } else {
                rule.trim()
            }
        } else {
            rule.trim()
        }

        val monitorZone = resolveZoneOrNull(timeZone)
        val normalizedLocalId = localZoneId.normalized().id
        val normalizedMonitorId = monitorZone?.normalized()?.id
        return if (normalizedMonitorId != null && normalizedMonitorId != normalizedLocalId) {
            "$text（${timeZone.trim()}）"
        } else {
            text
        }
    }

    /**
     * Formats cadence alone (`持续运行`, `每 10 分钟`, `每天 09:00`, `定时 12月5日 09:00`).
     */
    fun formatCadence(
        record: MonitorRecord,
        localZoneId: ZoneId = ZoneId.systemDefault(),
    ): String {
        if (record.stream) return "持续运行"
        val interval = record.intervalMs
        if (interval != null && interval > 0L) {
            return "每 ${formatIntervalChinese(interval)}"
        }
        val cron = record.cron?.takeIf { it.isNotBlank() }
        if (cron != null) {
            return formatCronCadence(cron, record.timeZone, localZoneId)
        }
        val atMs = parseStrictRfc3339Ms(record.at.orEmpty()) ?: return ""
        return "定时 ${formatMonitorDateTime(atMs, localZoneId)}"
    }

    /**
     * Full summary (`每 10 分钟 · 下次 14:32`, `每天 09:00 · 下次 12月6日 09:00`, `定时 12月5日 09:00 · 检查中`).
     */
    fun formatScheduleSummary(
        record: MonitorRecord,
        nowEpochMs: Long,
        localZoneId: ZoneId = ZoneId.systemDefault(),
    ): String {
        val cadence = formatCadence(record, localZoneId)
        if (record.stream) return cadence

        val tail = when (val next = evaluateNextFire(record, nowEpochMs, localZoneId)) {
            is NextFireEvaluation.Checking -> "检查中"
            is NextFireEvaluation.ScheduledAt -> {
                val atMs = parseStrictRfc3339Ms(record.at.orEmpty())
                val isInterval = (record.intervalMs ?: 0L) > 0L
                if (isInterval || next.epochMs != atMs) {
                    "下次 ${formatMonitorTime(next.epochMs, nowEpochMs, localZoneId)}"
                } else {
                    ""
                }
            }
            is NextFireEvaluation.Invalid -> ""
        }
        return listOf(cadence, tail).filter { it.isNotEmpty() }.joinToString(" · ")
    }

    fun formatMonitorDateTime(epochMs: Long, zoneId: ZoneId = ZoneId.systemDefault()): String {
        val zdt = Instant.ofEpochMilli(epochMs).atZone(zoneId)
        return "${zdt.monthValue}月${zdt.dayOfMonth}日 ${pad2(zdt.hour)}:${pad2(zdt.minute)}"
    }

    fun formatMonitorTime(epochMs: Long, nowEpochMs: Long, zoneId: ZoneId = ZoneId.systemDefault()): String {
        val target = Instant.ofEpochMilli(epochMs).atZone(zoneId)
        val now = Instant.ofEpochMilli(nowEpochMs).atZone(zoneId)
        return if (target.toLocalDate() == now.toLocalDate()) {
            "${pad2(target.hour)}:${pad2(target.minute)}"
        } else {
            formatMonitorDateTime(epochMs, zoneId)
        }
    }

    internal fun parseStrictRfc3339Ms(raw: String): Long? {
        val trimmed = raw.trim()
        if (!rfc3339Regex.matches(trimmed)) return null
        return try {
            OffsetDateTime.parse(trimmed).toInstant().toEpochMilli()
        } catch (e: DateTimeParseException) {
            null
        }
    }

    private fun resolveZoneOrNull(raw: String): ZoneId? {
        val trimmed = raw.trim()
        if (trimmed.isEmpty()) return null
        return try {
            ZoneId.of(trimmed)
        } catch (e: DateTimeException) {
            null
        }
    }

    private fun matchesDay(cron: ParsedCronSchedule, zdt: ZonedDateTime): Boolean {
        val domMatch = zdt.dayOfMonth in cron.daysOfMonth
        val cronDow = zdt.dayOfWeek.value % 7
        val dowMatch = cronDow in cron.daysOfWeek
        return when {
            cron.domWildcard && cron.dowWildcard -> true
            cron.domWildcard -> dowMatch
            cron.dowWildcard -> domMatch
            else -> domMatch || dowMatch
        }
    }

    private fun substituteAliases(field: String, aliases: Map<String, Int>): String {
        var out = field.uppercase(Locale.ROOT)
        for ((name, num) in aliases) {
            out = out.replace(name, num.toString())
        }
        return out
    }

    private fun parseField(field: String, minVal: Int, maxVal: Int): Set<Int>? {
        if (field.isEmpty()) return null
        val values = LinkedHashSet<Int>()
        for (part in field.split(',')) {
            if (part.isEmpty()) return null
            val slashIdx = part.indexOf('/')
            val rangePart = if (slashIdx >= 0) part.substring(0, slashIdx) else part
            val step = if (slashIdx >= 0) {
                part.substring(slashIdx + 1).toIntOrNull()?.takeIf { it > 0 } ?: return null
            } else {
                1
            }

            val (start, end) = when {
                rangePart == "*" -> minVal to maxVal
                rangePart.contains('-') -> {
                    val dashIdx = rangePart.indexOf('-')
                    val a = rangePart.substring(0, dashIdx).toIntOrNull() ?: return null
                    val b = rangePart.substring(dashIdx + 1).toIntOrNull() ?: return null
                    if (a > b || a < minVal || b > maxVal) return null
                    a to b
                }
                else -> {
                    val single = rangePart.toIntOrNull() ?: return null
                    if (single !in minVal..maxVal) return null
                    if (slashIdx >= 0) single to maxVal else single to single
                }
            }
            var v = start
            while (v <= end) {
                values.add(v)
                v += step
            }
        }
        return values.takeIf { it.isNotEmpty() }
    }

    private fun pad2(value: Int): String = value.toString().padStart(2, '0')
}
