package com.github.xrchitron.berth

import java.util.Locale
import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt

const val PLUGIN_VERSION = "0.1.5"
const val DEFAULT_RELEASE_BASE_URL = "https://github.com/xrchitron/berth/releases/download"

data class MemoryMetrics(
    val freePct: Int,
    val pressure: String,
    val totalBytes: Long,
    val freeSource: String,
    val pressureSource: String,
    val cpuPct: Int = 0,
    val cpus: Int = 0,
    val cpuSupported: Boolean = false,
    val cpuSource: String = ""
)

data class HolderView(
    val id: Long,
    val label: String,
    val key: String = "",
    val source: String = "",
    val priority: String = "",
    val estimateMB: Int = 0,
    val currentMB: Int = 0,
    val estimateSource: String = "",
    val pid: Int = 0,
    val since: String = "",
    val elapsedSec: Int = 0,
    val avgDurationMs: Long = 0,
    val inheritedFrom: String = "",
    val forced: Boolean = false,
    val nonBlocking: Boolean = false
)

data class LeaseView(
    val id: Long,
    val label: String,
    val source: String = "",
    val weightMB: Int = 0,
    val sessionId: String = "",
    val since: String = "",
    val expiresAt: String = "",
    val heldSec: Int = 0,
    val expiresInSec: Int = 0,
    val shadow: Boolean = false,
    val forced: Boolean = false,
    val nonBlocking: Boolean = false
)

data class WaiterSnapshot(
    val position: Int,
    val label: String,
    val priority: String,
    val source: String = "",
    val estimateMB: Int = 0,
    val estimateSource: String = "",
    val queuedAt: String = "",
    val reason: String = "",
    val etaSec: Int = 0,
    val id: Long = 0L,
    val mode: String = "",
    val pid: Int = 0,
    val promoted: Boolean = false
)

data class RunningProcess(
    val pid: Int,
    val elapsed: String,
    val command: String
)

data class ComposeProject(
    val project: String,
    val containers: Int,
    val oldestStatus: String
)

data class StatusResponse(
    val daemonVersion: String,
    val daemonPid: Int = 0,
    val mode: String,
    val policy: String,
    val budgetMB: Int,
    val heldMB: Int,
    val remainingMB: Int,
    val minFreePct: Int,
    val settleSec: Int,
    val maxCpuPct: Int = 0,
    val cpuPct: Int? = null,
    val cpus: Int = 0,
    val memory: MemoryMetrics,
    val swap: String = "",
    val running: List<HolderView> = emptyList(),
    val leases: List<LeaseView> = emptyList(),
    val waiting: List<WaiterSnapshot> = emptyList(),
    val testProcesses: List<RunningProcess> = emptyList(),
    val composeProjects: List<ComposeProject> = emptyList(),
    val composeError: String = ""
)

data class LearnedKeyStat(
    val key: String,
    val display: String,
    val label: String,
    val sampleCount: Int,
    val estimateMB: Int,
    val estimateSource: String,
    val lastPeakMB: Int,
    val avgDurationMs: Long = 0,
    val lastSeen: String = ""
)

data class TelemetryEntry(
    val timestamp: String,
    val label: String,
    val key: String,
    val cmdClass: String = "",
    val policy: String = "",
    val estimateMB: Int = 0,
    val estimateSource: String = "",
    val learnedEstimateMB: Int = 0,
    val staticEstimateMB: Int = 0,
    val peakMB: Int = 0,
    val waitMs: Long = 0,
    val durationMs: Long = 0,
    val exitCode: Int = 0,
    val outcome: String = "",
    val inherited: Boolean = false,
    val forced: Boolean = false,
    val pressureAtStart: String = "",
    val pressureAtEnd: String = ""
)

data class TelemetrySummary(
    val totalRuns: Int = 0,
    val learnedRuns: Int = 0,
    val staticRuns: Int = 0,
    val coveragePct: Double = 0.0,
    val avgErrorMB: Int = 0,
    val totalWaitMs: Long = 0,
    val criticalExcursions: Int = 0,
    val recent: List<TelemetryEntry> = emptyList()
)

data class ShadowEntry(
    val timestamp: String,
    val label: String,
    val key: String,
    val cmdClass: String = "",
    val heavyRunWeightMB: Int = 0,
    val heavyRunWaitMs: Long = 0,
    val berthEstimateMB: Int = 0,
    val berthEstimateSource: String = "",
    val berthWouldAdmit: Boolean = false,
    val berthWaitReason: String = "",
    val peakMB: Int = 0,
    val durationMs: Long = 0,
    val outcome: String = "",
    val pressureAtStart: String = "",
    val pressureAtEnd: String = ""
)

data class ShadowSummary(
    val totalRuns: Int = 0,
    val coveragePct: Double = 0.0,
    val wouldWaitCount: Int = 0,
    val avgSavedWeightMB: Int = 0,
    val avgWaitDeltaMs: Long = 0,
    val criticalExcursions: Int = 0,
    val footprintSuccessPct: Double = 0.0,
    val recent: List<ShadowEntry> = emptyList()
)

data class StatsResponse(
    val policy: String,
    val minSamples: Int,
    val p90SafetyMargin: Double,
    val learned: List<LearnedKeyStat> = emptyList(),
    val telemetry: TelemetrySummary = TelemetrySummary(),
    val shadow: ShadowSummary = ShadowSummary(),
    val learnedTotalCount: Int = learned.size
)

data class VersionInfo(
    val version: String,
    val revision: String = "",
    val goos: String = "",
    val goarch: String = ""
)

data class DoctorCheck(
    val id: String,
    val status: String,
    val installed: Boolean? = null,
    val path: String = "",
    val summary: String = ""
)

data class DoctorResponse(
    val ok: Boolean,
    val version: String,
    val os: String,
    val arch: String,
    val berthHome: String,
    val checks: List<DoctorCheck> = emptyList()
)

data class SetupAgentResult(
    val agent: String,
    val hookInstalled: Boolean,
    val skillInstalled: Boolean,
    val skipped: Boolean = false,
    val configPath: String,
    val note: String
)

data class SetupResponse(
    val ok: Boolean,
    val action: String,
    val dryRun: Boolean,
    val binaryPath: String,
    val summary: String = "",
    val agents: List<SetupAgentResult> = emptyList()
)

enum class BinaryStatus {
    READY,
    OUTDATED,
    MISSING,
    UNSUPPORTED
}

data class BinaryState(
    val status: BinaryStatus,
    val path: String?,
    val version: String?,
    val expectedVersion: String = PLUGIN_VERSION,
    val platform: String,
    val arch: String,
    val berthHome: String
)

enum class StatusBarTone {
    NORMAL,
    WARNING,
    ERROR
}

data class StatusBarSnapshot(
    val text: String,
    val tone: StatusBarTone,
    val tooltip: String
)

data class BerthViewState(
    val binary: BinaryState,
    val status: StatusResponse?,
    val stats: StatsResponse?,
    val doctor: DoctorResponse?,
    val statusBar: StatusBarSnapshot,
    val lastUpdatedAtMs: Long?,
    val error: String?
)

data class ActionResult(
    val ok: Boolean,
    val message: String,
    val state: BerthViewState,
    val setup: SetupResponse? = null,
    val informational: Boolean = false
)

data class QueueActionResponse(
    val action: String,
    val ok: Boolean,
    val id: Long = 0L,
    val label: String = "",
    val position: Int = 0,
    val granted: Boolean = false,
    val forced: Boolean = false,
    val alreadyRunning: Boolean = false,
    val alreadyFinished: Boolean = false,
    val terminalState: String = "",
    val outcome: String = "",
    val message: String = ""
)

data class InstallResult(
    val binaryPath: String,
    val version: String,
    val sha256: String,
    val assetName: String
)

fun formatGB(mb: Int): String {
    val gb = max(0, mb).toDouble() / 1024.0
    return String.format(Locale.US, "%.1f", gb)
}

fun formatDurationShort(totalSec: Int): String {
    val sec = max(0, totalSec)
    if (sec < 60) {
        return "${sec}s"
    }
    val mins = sec / 60
    val remSec = sec % 60
    if (mins < 60) {
        return if (remSec > 0) "${mins}m ${remSec}s" else "${mins}m"
    }
    val hours = mins / 60
    val remMins = mins % 60
    return if (remMins > 0) "${hours}h ${remMins}m" else "${hours}h"
}

fun sourceBadgeLabel(source: String?): String = when (source) {
    "learned-p90" -> "P90"
    "explicit", "explicit-gb" -> "explicit"
    "prior" -> "prior"
    "class" -> "class"
    null, "" -> "default"
    else -> source
}

private val SEMVER_REGEX = Regex("^(\\d+)\\.(\\d+)\\.(\\d+)")

fun parseSemver(raw: String?): Triple<Int, Int, Int>? {
    if (raw.isNullOrBlank()) return null
    val cleaned = raw.trim().removePrefix("v")
    val match = SEMVER_REGEX.find(cleaned) ?: return null
    return Triple(
        match.groupValues[1].toInt(),
        match.groupValues[2].toInt(),
        match.groupValues[3].toInt()
    )
}

/**
 * Returns -1 when installed < expected, 0 when equal (or dev build), and 1 when installed > expected.
 */
fun compareVersions(installed: String?, expected: String): Int {
    if (installed.isNullOrBlank()) return -1
    if (installed == "dev" || installed.startsWith("dev-")) return 0
    val a = parseSemver(installed) ?: return 0
    val b = parseSemver(expected) ?: return 0
    if (a.first != b.first) return a.first.compareTo(b.first)
    if (a.second != b.second) return a.second.compareTo(b.second)
    return a.third.compareTo(b.third)
}

fun deriveStatusBar(
    binary: BinaryState,
    status: StatusResponse?,
    error: String?
): StatusBarSnapshot {
    if (binary.status == BinaryStatus.UNSUPPORTED) {
        return StatusBarSnapshot(
            text = "Berth · unsupported OS",
            tone = StatusBarTone.WARNING,
            tooltip = "Berth supports macOS and Linux (detected ${binary.platform}/${binary.arch})."
        )
    }
    if (binary.status == BinaryStatus.MISSING) {
        return StatusBarSnapshot(
            text = "Berth · setup needed",
            tone = StatusBarTone.ERROR,
            tooltip = "Berth binary not installed. Click to open the Berth tool window and install."
        )
    }
    if (status == null) {
        return StatusBarSnapshot(
            text = "Berth · setup needed",
            tone = StatusBarTone.ERROR,
            tooltip = if (!error.isNullOrBlank()) "Berth status unavailable: $error" else "Berth daemon not reachable yet."
        )
    }

    val runningCount = status.running.size
    val leaseCount = status.leases.count { !it.shadow }
    val waitingCount = status.waiting.size
    val held = formatGB(status.heldMB)
    val budget = formatGB(status.budgetMB)
    val freePct = min(100, max(0, status.memory.freePct))
    val resolvedCpuPct = status.cpuPct ?: if (status.memory.cpuSupported) status.memory.cpuPct else null
    val cpuTip = if (resolvedCpuPct != null) " · CPU ${min(100, max(0, resolvedCpuPct))}%" else ""

    if (status.memory.pressure == "critical") {
        return StatusBarSnapshot(
            text = "Berth · critical",
            tone = StatusBarTone.ERROR,
            tooltip = "Critical memory pressure ($freePct% free$cpuTip, $held/$budget GB held, $runningCount running, $waitingCount waiting)."
        )
    }
    if (waitingCount > 0) {
        return StatusBarSnapshot(
            text = "Berth · +$waitingCount waiting",
            tone = StatusBarTone.WARNING,
            tooltip = "$held/$budget GB held · $runningCount running · $leaseCount leases · $waitingCount waiting ($freePct% free$cpuTip, pressure ${status.memory.pressure})."
        )
    }
    if (runningCount > 0) {
        val runLabel = if (runningCount == 1) "1 run" else "$runningCount runs"
        return StatusBarSnapshot(
            text = "Berth $held/$budget GB · $runLabel",
            tone = StatusBarTone.NORMAL,
            tooltip = "$held/$budget GB held · $runningCount running · $leaseCount leases · $freePct% free$cpuTip (pressure ${status.memory.pressure})."
        )
    }
    if (leaseCount > 0) {
        val leaseLabel = if (leaseCount == 1) "1 lease" else "$leaseCount leases"
        return StatusBarSnapshot(
            text = "Berth · $freePct% free · $leaseLabel",
            tone = StatusBarTone.NORMAL,
            tooltip = "$leaseLabel active (non-blocking) · $budget GB budget available · $freePct% free$cpuTip (pressure ${status.memory.pressure})."
        )
    }
    return StatusBarSnapshot(
        text = "Berth · $freePct% free",
        tone = StatusBarTone.NORMAL,
        tooltip = "Idle · $budget GB budget available · $freePct% free$cpuTip (pressure ${status.memory.pressure})."
    )
}

fun budgetPercent(status: StatusResponse?): Int {
    if (status == null || status.budgetMB <= 0) return 0
    return min(100, max(0, ((status.heldMB.toDouble() / status.budgetMB.toDouble()) * 100.0).roundToInt()))
}
