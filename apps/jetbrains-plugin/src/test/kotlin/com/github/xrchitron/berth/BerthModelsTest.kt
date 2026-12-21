package com.github.xrchitron.berth

import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Test

class BerthModelsTest {

    private fun readyBinary() = BinaryState(
        status = BinaryStatus.READY,
        path = "/usr/local/bin/berth",
        version = "0.1.0",
        expectedVersion = "0.1.0",
        platform = "darwin",
        arch = "arm64",
        berthHome = "/tmp/berth"
    )

    private fun sampleStatus(
        heldMB: Int = 0,
        pressure: String = "normal",
        freePct: Int = 46,
        cpuPct: Int? = 24,
        cpus: Int = 10,
        maxCpuPct: Int = 90,
        running: List<HolderView> = emptyList(),
        leases: List<LeaseView> = emptyList(),
        waiting: List<WaiterSnapshot> = emptyList()
    ) = StatusResponse(
        daemonVersion = "0.1.0",
        mode = "daemon",
        policy = "learned",
        budgetMB = 4403,
        heldMB = heldMB,
        remainingMB = 4403 - heldMB,
        minFreePct = 25,
        settleSec = 30,
        maxCpuPct = maxCpuPct,
        cpuPct = cpuPct,
        cpus = cpus,
        memory = MemoryMetrics(
            freePct = freePct,
            pressure = pressure,
            totalBytes = 17179869184L,
            freeSource = "memory_pressure",
            pressureSource = "sysctl"
        ),
        running = running,
        leases = leases,
        waiting = waiting
    )

    @Test
    fun `derives status bar text and tone across idle, running, waiting, critical, and missing states`() {
        val idle = deriveStatusBar(readyBinary(), sampleStatus(), null)
        assertEquals("Berth · 46% free", idle.text)
        assertEquals(StatusBarTone.NORMAL, idle.tone)
        assertEquals(true, idle.tooltip.contains("CPU 24%"))

        val running = deriveStatusBar(
            readyBinary(),
            sampleStatus(
                heldMB = 2150,
                running = listOf(HolderView(id = 1, label = "go test", estimateMB = 2150))
            ),
            null
        )
        assertEquals("Berth 2.1/4.3 GB · 1 run", running.text)
        assertEquals(StatusBarTone.NORMAL, running.tone)

        val leaseOnly = deriveStatusBar(
            readyBinary(),
            sampleStatus(
                heldMB = 0,
                leases = listOf(LeaseView(id = 2, label = "dev-stack", weightMB = 0, nonBlocking = true))
            ),
            null
        )
        assertEquals("Berth · 46% free · 1 lease", leaseOnly.text)
        assertEquals(StatusBarTone.NORMAL, leaseOnly.tone)
        assertEquals(true, leaseOnly.tooltip.contains("non-blocking"))

        val waiting = deriveStatusBar(
            readyBinary(),
            sampleStatus(
                waiting = listOf(
                    WaiterSnapshot(1, "job-1", "interactive", reason = "budget full"),
                    WaiterSnapshot(2, "job-2", "background", reason = "budget full")
                )
            ),
            null
        )
        assertEquals("Berth · +2 waiting", waiting.text)
        assertEquals(StatusBarTone.WARNING, waiting.tone)

        val critical = deriveStatusBar(
            readyBinary(),
            sampleStatus(pressure = "critical", freePct = 9),
            null
        )
        assertEquals("Berth · critical", critical.text)
        assertEquals(StatusBarTone.ERROR, critical.tone)

        val missing = deriveStatusBar(
            readyBinary().copy(status = BinaryStatus.MISSING, path = null, version = null),
            null,
            null
        )
        assertEquals("Berth · setup needed", missing.text)
        assertEquals(StatusBarTone.ERROR, missing.tone)
    }

    @Test
    fun `formats sizes, durations, source badges, and compares semver versions`() {
        assertEquals("2.0", formatGB(2048))
        assertEquals("1h 1m", formatDurationShort(3665))
        assertEquals("P90", sourceBadgeLabel("learned-p90"))
        assertEquals(-1, compareVersions("0.0.9", "0.1.0"))
        assertEquals(0, compareVersions("v0.1.0", "0.1.0"))
        assertEquals(0, compareVersions("dev-1234567", "0.1.0"))
        assertEquals(1, compareVersions("0.2.0", "0.1.0"))
    }
}
