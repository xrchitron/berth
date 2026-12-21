package com.github.xrchitron.berth

import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertNotNull
import org.junit.jupiter.api.Assertions.assertNull
import org.junit.jupiter.api.Assertions.assertTrue
import org.junit.jupiter.api.Test

class BerthJsonParserTest {

    @Test
    fun `parses berth status JSON with running jobs, leases, waiting queue, and escaped strings`() {
        val raw = """
            {
              "daemonVersion": "0.1.0",
              "daemonPid": 4242,
              "mode": "daemon",
              "policy": "learned",
              "budgetMB": 4403,
              "heldMB": 2150,
              "remainingMB": 2253,
              "minFreePct": 25,
              "settleSec": 30,
              "maxCpuPct": 90,
              "cpuPct": 42,
              "cpus": 10,
              "memory": {
                "freePct": 44,
                "pressure": "normal",
                "totalBytes": 17179869184,
                "freeSource": "memory_pressure",
                "pressureSource": "sysctl",
                "cpuPct": 42,
                "cpus": 10,
                "cpuSupported": true
              },
              "swap": "total = 1024M",
              "running": [
                {
                  "id": 1,
                  "label": "repo \"core\" \u00b7 go test",
                  "source": "hook-claude",
                  "estimateMB": 2150,
                  "currentMB": 1024,
                  "estimateSource": "learned-p90",
                  "pid": 9001,
                  "since": "2026-01-01T00:00:00Z",
                  "elapsedSec": 45,
                  "forced": true,
                  "nonBlocking": true
                }
              ],
              "leases": [
                {
                  "id": 2,
                  "label": "dev-stack",
                  "weightMB": 0,
                  "sessionId": "sess-1",
                  "since": "2026-01-01T00:00:00Z",
                  "expiresAt": "2026-01-01T00:30:00Z",
                  "heldSec": 60,
                  "expiresInSec": 1740,
                  "shadow": false,
                  "forced": true,
                  "nonBlocking": true
                }
              ],
              "waiting": [
                {
                  "id": 19,
                  "mode": "exec",
                  "pid": 9100,
                  "position": 1,
                  "label": "npm test",
                  "priority": "interactive",
                  "promoted": true,
                  "estimateMB": 1536,
                  "queuedAt": "2026-01-01T00:00:10Z",
                  "reason": "budget full",
                  "etaSec": 30
                }
              ]
            }
        """.trimIndent()

        val status = BerthJsonParser.parseStatusResponse(raw)
        assertNotNull(status)
        status!!
        assertEquals("0.1.0", status.daemonVersion)
        assertEquals(4403, status.budgetMB)
        assertEquals(44, status.memory.freePct)
        assertEquals(42, status.cpuPct)
        assertEquals(10, status.cpus)
        assertEquals(90, status.maxCpuPct)
        assertEquals(17179869184L, status.memory.totalBytes)
        assertEquals(1, status.running.size)
        assertEquals("repo \"core\" \u00b7 go test", status.running[0].label)
        assertEquals(true, status.running[0].forced)
        assertEquals(true, status.running[0].nonBlocking)
        assertEquals(1, status.leases.size)
        assertEquals("dev-stack", status.leases[0].label)
        assertEquals(0, status.leases[0].weightMB)
        assertEquals(true, status.leases[0].forced)
        assertEquals(true, status.leases[0].nonBlocking)
        assertEquals(1, status.waiting.size)
        assertEquals(19L, status.waiting[0].id)
        assertEquals("exec", status.waiting[0].mode)
        assertEquals(9100, status.waiting[0].pid)
        assertEquals(true, status.waiting[0].promoted)
        assertEquals("budget full", status.waiting[0].reason)
    }

    @Test
    fun `parses queue bump and force JSON responses and invokes CLI flags`() {
        val raw = """{"action":"force","ok":true,"id":42,"label":"api: int","granted":true,"forced":true,"message":"force-started \"api: int\" (holder id:42)"}"""
        val parsed = BerthJsonParser.parseQueueActionResponse(raw)
        assertNotNull(parsed)
        parsed!!
        assertEquals("force", parsed.action)
        assertEquals(true, parsed.ok)
        assertEquals(42L, parsed.id)
        assertEquals(true, parsed.granted)
        assertEquals(true, parsed.forced)

        val recorded = ArrayList<List<String>>()
        val client = BerthCliClient(
            env = mapOf("BERTH_HOME" to "/tmp/berth-jb-test"),
            osName = "Mac OS X",
            osArch = "aarch64",
            userHome = "/Users/dev",
            isExecutableFn = { true },
            execFn = { _, args, _, _ ->
                recorded.add(args)
                ExecResult(stdout = raw, stderr = "", exitCode = 0)
            }
        )
        val (bumpResp, bumpRes) = client.runQueueBump("/usr/local/bin/berth", 19L)
        assertEquals(0, bumpRes.exitCode)
        assertNotNull(bumpResp)
        assertEquals(listOf("queue", "bump", "--id", "19", "--json"), recorded[0])

        val (forceResp, forceRes) = client.runQueueForce("/usr/local/bin/berth", 19L)
        assertEquals(0, forceRes.exitCode)
        assertEquals(true, forceResp?.forced)
        assertEquals(false, forceResp?.alreadyRunning)
        assertEquals(listOf("queue", "force", "--id", "19", "--json"), recorded[1])

        val alreadyRaw = """{"action":"force","ok":true,"id":56,"label":"api: build","granted":true,"alreadyRunning":true,"message":"job \"api: build\" [id:56] is already running (started 3s ago)"}"""
        val alreadyParsed = BerthJsonParser.parseQueueActionResponse(alreadyRaw)
        assertNotNull(alreadyParsed)
        assertEquals(true, alreadyParsed!!.ok)
        assertEquals(56L, alreadyParsed.id)
        assertEquals(true, alreadyParsed.granted)
        assertEquals(false, alreadyParsed.forced)
        assertEquals(true, alreadyParsed.alreadyRunning)
        assertTrue(alreadyParsed.message.contains("already running"))

        val finishedOkRaw = """{"action":"force","ok":false,"id":57,"label":"api: test","alreadyFinished":true,"terminalState":"completed","outcome":"ok","message":"job \"api: test\" [id:57] already finished (ok, 4s ago)"}"""
        val finishedOkParsed = BerthJsonParser.parseQueueActionResponse(finishedOkRaw)
        assertNotNull(finishedOkParsed)
        assertEquals(false, finishedOkParsed!!.ok)
        assertEquals(true, finishedOkParsed.alreadyFinished)
        assertEquals("completed", finishedOkParsed.terminalState)
        assertEquals("ok", finishedOkParsed.outcome)
    }

    @Test
    fun `treats null status arrays as empty lists and rejects malformed JSON`() {
        val raw = """
            {
              "daemonVersion": "0.1.0",
              "mode": "fallback",
              "policy": "learned",
              "budgetMB": 4096,
              "heldMB": 0,
              "remainingMB": 4096,
              "minFreePct": 25,
              "settleSec": 30,
              "memory": { "freePct": 50, "pressure": "normal", "totalBytes": 8589934592, "freeSource": "vm_stat", "pressureSource": "sysctl" },
              "running": null,
              "leases": null,
              "waiting": null
            }
        """.trimIndent()

        val status = BerthJsonParser.parseStatusResponse(raw)
        assertNotNull(status)
        assertTrue(status!!.running.isEmpty())
        assertTrue(status.leases.isEmpty())
        assertTrue(status.waiting.isEmpty())
        assertNull(status.cpuPct)

        assertNull(BerthJsonParser.parseStatusResponse("not-json"))
        assertNull(BerthJsonParser.parseStatusResponse("{}"))
    }

    @Test
    fun `parses stats, doctor, setup, and version JSON payloads`() {
        val statsRaw = """
            {
              "policy": "learned",
              "minSamples": 3,
              "p90SafetyMargin": 1.1,
              "learnedTotalCount": 683,
              "learned": [
                {
                  "key": "k1",
                  "display": "berth · go test",
                  "label": "go test",
                  "sampleCount": 5,
                  "estimateMB": 1024,
                  "estimateSource": "learned-p90",
                  "lastPeakMB": 920
                }
              ],
              "telemetry": {
                "totalRuns": 5,
                "learnedRuns": 4,
                "staticRuns": 1,
                "coveragePct": 96.5,
                "avgErrorMB": 35,
                "totalWaitMs": 4000,
                "criticalExcursions": 0,
                "recent": []
              },
              "shadow": {
                "totalRuns": 0,
                "coveragePct": 0,
                "wouldWaitCount": 0,
                "recent": []
              }
            }
        """.trimIndent()
        val stats = BerthJsonParser.parseStatsResponse(statsRaw)
        assertNotNull(stats)
        assertEquals(1, stats!!.learned.size)
        assertEquals(683, stats.learnedTotalCount)
        assertEquals(96.5, stats.telemetry.coveragePct, 0.01)

        val statsRecorded = ArrayList<List<String>>()
        val statsClient = BerthCliClient(
            env = mapOf("BERTH_HOME" to "/tmp/berth-jb-test"),
            osName = "Mac OS X",
            osArch = "aarch64",
            userHome = "/Users/dev",
            isExecutableFn = { true },
            execFn = { _, args, _, _ ->
                statsRecorded.add(args)
                ExecResult(stdout = statsRaw, stderr = "", exitCode = 0)
            }
        )
        val fetchedStats = statsClient.fetchStats("/usr/local/bin/berth")
        assertNotNull(fetchedStats)
        assertEquals(683, fetchedStats!!.learnedTotalCount)
        assertEquals(listOf("stats", "--json", "--limit", "200"), statsRecorded[0])

        val doctorRaw = """
            {
              "ok": true,
              "version": "0.1.0",
              "os": "darwin",
              "arch": "arm64",
              "berthHome": "/tmp/berth",
              "checks": [
                { "id": "hook.claude", "status": "ok", "installed": true, "path": "/home/u/.claude/settings.json", "summary": "installed" }
              ]
            }
        """.trimIndent()
        val doctor = BerthJsonParser.parseDoctorResponse(doctorRaw)
        assertNotNull(doctor)
        assertEquals(true, doctor!!.checks[0].installed)

        val setupRaw = """
            {
              "ok": true,
              "action": "install",
              "dryRun": false,
              "binaryPath": "/usr/local/bin/berth",
              "agents": [
                { "agent": "codex", "hookInstalled": true, "skillInstalled": true, "configPath": "/home/u/.codex/hooks.json", "note": "Run /hooks" }
              ]
            }
        """.trimIndent()
        val setup = BerthJsonParser.parseSetupResponse(setupRaw)
        assertNotNull(setup)
        assertEquals("Run /hooks", setup!!.agents[0].note)

        val ver = BerthJsonParser.parseVersionInfo("""{"version":"0.1.0","goos":"darwin","goarch":"arm64"}""")
        assertEquals("0.1.0", ver?.version)
    }

    @Test
    fun `falls back to stats --json when legacy binary rejects --limit and resets cache on binary path or version change`() {
        val legacyStatsRaw = """
            {
              "policy": "learned",
              "minSamples": 3,
              "p90SafetyMargin": 1.1,
              "learned": [
                {
                  "key": "k1",
                  "display": "berth · go test",
                  "label": "go test",
                  "sampleCount": 5,
                  "estimateMB": 1024,
                  "estimateSource": "learned-p90",
                  "lastPeakMB": 920
                }
              ],
              "telemetry": {
                "totalRuns": 5,
                "learnedRuns": 4,
                "staticRuns": 1,
                "coveragePct": 96.5,
                "avgErrorMB": 35,
                "totalWaitMs": 4000,
                "criticalExcursions": 0,
                "recent": []
              },
              "shadow": {
                "totalRuns": 0,
                "coveragePct": 0,
                "wouldWaitCount": 0,
                "recent": []
              }
            }
        """.trimIndent()

        var reportedVersion = "0.1.4"
        val statsInvocations = ArrayList<Pair<String, List<String>>>()

        val client = BerthCliClient(
            env = mapOf("BERTH_HOME" to "/tmp/berth-jb-legacy"),
            osName = "Mac OS X",
            osArch = "aarch64",
            userHome = "/Users/dev",
            isExecutableFn = { true },
            execFn = { bin, args, _, _ ->
                if (args.firstOrNull() == "version") {
                    ExecResult(
                        stdout = """{"version":"$reportedVersion","goos":"darwin","goarch":"arm64"}""",
                        stderr = "",
                        exitCode = 0
                    )
                } else if (args.firstOrNull() == "stats") {
                    statsInvocations.add(Pair(bin, args))
                    if (args.contains("--limit") && reportedVersion == "0.1.4") {
                        ExecResult(
                            stdout = "",
                            stderr = "berth stats: unexpected argument \"--limit\"\n",
                            exitCode = 2
                        )
                    } else {
                        ExecResult(stdout = legacyStatsRaw, stderr = "", exitCode = 0)
                    }
                } else {
                    ExecResult(stdout = "{}", stderr = "", exitCode = 0)
                }
            }
        )

        // 1. Legacy v0.1.4 binary rejects --limit -> retries immediately with ["stats", "--json"].
        client.inspectBinary("/legacy/bin/berth")
        val first = client.fetchStats("/legacy/bin/berth")
        assertNotNull(first)
        assertEquals(1, first!!.learnedTotalCount)
        assertEquals(
            listOf(
                Pair("/legacy/bin/berth", listOf("stats", "--json", "--limit", "200")),
                Pair("/legacy/bin/berth", listOf("stats", "--json"))
            ),
            statsInvocations
        )

        // 2. Subsequent poll on same binary + version uses cache and skips --limit directly.
        statsInvocations.clear()
        val second = client.fetchStats("/legacy/bin/berth")
        assertNotNull(second)
        assertEquals(
            listOf(Pair("/legacy/bin/berth", listOf("stats", "--json"))),
            statsInvocations
        )

        // 3. Switching binaryPath resets cache and tries --limit 200 again.
        statsInvocations.clear()
        reportedVersion = "0.1.5"
        val third = client.fetchStats("/upgraded/bin/berth")
        assertNotNull(third)
        assertEquals(
            listOf(Pair("/upgraded/bin/berth", listOf("stats", "--json", "--limit", "200"))),
            statsInvocations
        )

        // 4. In-place upgrade of the same binaryPath (detected via inspectBinary) also re-enables --limit 200.
        reportedVersion = "0.1.4"
        client.inspectBinary("/in-place/bin/berth")
        client.fetchStats("/in-place/bin/berth")
        statsInvocations.clear()
        reportedVersion = "0.1.5"
        client.inspectBinary("/in-place/bin/berth")
        val fourth = client.fetchStats("/in-place/bin/berth")
        assertNotNull(fourth)
        assertEquals(
            listOf(Pair("/in-place/bin/berth", listOf("stats", "--json", "--limit", "200"))),
            statsInvocations
        )
    }
}
