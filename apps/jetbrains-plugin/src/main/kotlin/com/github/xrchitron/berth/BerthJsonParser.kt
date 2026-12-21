package com.github.xrchitron.berth

/**
 * Lightweight zero-dependency RFC 8259 JSON parser and typed decoders for `berth --json` outputs.
 */
object BerthJsonParser {

    sealed class JsonValue {
        data class Obj(val fields: Map<String, JsonValue>) : JsonValue()
        data class Arr(val items: List<JsonValue>) : JsonValue()
        data class Str(val value: String) : JsonValue()
        data class Num(val raw: String) : JsonValue() {
            fun asInt(default: Int = 0): Int = raw.toDoubleOrNull()?.toInt() ?: default
            fun asLong(default: Long = 0L): Long = raw.toLongOrNull() ?: raw.toDoubleOrNull()?.toLong() ?: default
            fun asDouble(default: Double = 0.0): Double = raw.toDoubleOrNull() ?: default
        }
        data class Bool(val value: Boolean) : JsonValue()
        data object Null : JsonValue()
    }

    fun parse(raw: String): JsonValue? {
        val trimmed = raw.trim()
        if (trimmed.isEmpty()) return null
        return try {
            val reader = Reader(trimmed)
            val value = reader.readValue()
            reader.skipWhitespace()
            if (reader.hasMore()) null else value
        } catch (_: IllegalArgumentException) {
            null
        }
    }

    fun parseVersionInfo(raw: String): VersionInfo? {
        val obj = parse(raw) as? JsonValue.Obj ?: return null
        val version = obj.str("version")
        if (version.isEmpty()) return null
        return VersionInfo(
            version = version,
            revision = obj.str("revision"),
            goos = obj.str("goos"),
            goarch = obj.str("goarch")
        )
    }

    fun parseStatusResponse(raw: String): StatusResponse? {
        val obj = parse(raw) as? JsonValue.Obj ?: return null
        val memObj = obj.obj("memory") ?: return null
        val freePctNum = memObj.fields["freePct"] as? JsonValue.Num ?: return null

        val topCpuPct = (obj.fields["cpuPct"] as? JsonValue.Num)?.asInt()
        val memCpuSupported = memObj.bool("cpuSupported")
        val memCpuPct = (memObj.fields["cpuPct"] as? JsonValue.Num)?.asInt()
        val resolvedCpuPct = topCpuPct ?: if (memCpuSupported) memCpuPct else null
        val resolvedCpus = obj.int("cpus").let { if (it > 0) it else memObj.int("cpus") }

        return StatusResponse(
            daemonVersion = obj.str("daemonVersion"),
            daemonPid = obj.int("daemonPid"),
            mode = obj.str("mode"),
            policy = obj.str("policy"),
            budgetMB = obj.int("budgetMB"),
            heldMB = obj.int("heldMB"),
            remainingMB = obj.int("remainingMB"),
            minFreePct = obj.int("minFreePct"),
            settleSec = obj.int("settleSec"),
            maxCpuPct = obj.int("maxCpuPct"),
            cpuPct = resolvedCpuPct,
            cpus = resolvedCpus,
            memory = MemoryMetrics(
                freePct = freePctNum.asInt(),
                pressure = memObj.str("pressure", "normal"),
                totalBytes = memObj.long("totalBytes"),
                freeSource = memObj.str("freeSource"),
                pressureSource = memObj.str("pressureSource"),
                cpuPct = memCpuPct ?: 0,
                cpus = memObj.int("cpus"),
                cpuSupported = memCpuSupported,
                cpuSource = memObj.str("cpuSource")
            ),
            swap = obj.str("swap"),
            running = obj.arr("running").mapNotNull { decodeHolder(it as? JsonValue.Obj) },
            leases = obj.arr("leases").mapNotNull { decodeLease(it as? JsonValue.Obj) },
            waiting = obj.arr("waiting").mapNotNull { decodeWaiter(it as? JsonValue.Obj) },
            testProcesses = obj.arr("testProcesses").mapNotNull { decodeRunningProcess(it as? JsonValue.Obj) },
            composeProjects = obj.arr("composeProjects").mapNotNull { decodeComposeProject(it as? JsonValue.Obj) },
            composeError = obj.str("composeError")
        )
    }

    fun parseStatsResponse(raw: String): StatsResponse? {
        val obj = parse(raw) as? JsonValue.Obj ?: return null
        val telObj = obj.obj("telemetry") ?: return null
        val shObj = obj.obj("shadow") ?: return null

        val learned = obj.arr("learned").mapNotNull { decodeLearnedKey(it as? JsonValue.Obj) }
        val rawTotal = (obj.fields["learnedTotalCount"] as? JsonValue.Num)?.asInt()
        val learnedTotalCount = maxOf(rawTotal ?: learned.size, learned.size)

        return StatsResponse(
            policy = obj.str("policy", "learned"),
            minSamples = obj.int("minSamples", 3),
            p90SafetyMargin = obj.double("p90SafetyMargin", 1.1),
            learned = learned,
            telemetry = TelemetrySummary(
                totalRuns = telObj.int("totalRuns"),
                learnedRuns = telObj.int("learnedRuns"),
                staticRuns = telObj.int("staticRuns"),
                coveragePct = telObj.double("coveragePct"),
                avgErrorMB = telObj.int("avgErrorMB"),
                totalWaitMs = telObj.long("totalWaitMs"),
                criticalExcursions = telObj.int("criticalExcursions"),
                recent = telObj.arr("recent").mapNotNull { decodeTelemetryEntry(it as? JsonValue.Obj) }
            ),
            shadow = ShadowSummary(
                totalRuns = shObj.int("totalRuns"),
                coveragePct = shObj.double("coveragePct"),
                wouldWaitCount = shObj.int("wouldWaitCount"),
                avgSavedWeightMB = shObj.int("avgSavedWeightMB"),
                avgWaitDeltaMs = shObj.long("avgWaitDeltaMs"),
                criticalExcursions = shObj.int("criticalExcursions"),
                footprintSuccessPct = shObj.double("footprintSuccessPct"),
                recent = shObj.arr("recent").mapNotNull { decodeShadowEntry(it as? JsonValue.Obj) }
            ),
            learnedTotalCount = learnedTotalCount
        )
    }

    fun parseDoctorResponse(raw: String): DoctorResponse? {
        val obj = parse(raw) as? JsonValue.Obj ?: return null
        val checksVal = obj.fields["checks"] as? JsonValue.Arr ?: return null
        return DoctorResponse(
            ok = obj.bool("ok"),
            version = obj.str("version"),
            os = obj.str("os"),
            arch = obj.str("arch"),
            berthHome = obj.str("berthHome"),
            checks = checksVal.items.mapNotNull { item ->
                val c = item as? JsonValue.Obj ?: return@mapNotNull null
                DoctorCheck(
                    id = c.str("id"),
                    status = c.str("status", "warn"),
                    installed = (c.fields["installed"] as? JsonValue.Bool)?.value,
                    path = c.str("path"),
                    summary = c.str("summary")
                )
            }
        )
    }

    fun parseSetupResponse(raw: String): SetupResponse? {
        val obj = parse(raw) as? JsonValue.Obj ?: return null
        val agentsVal = obj.fields["agents"] as? JsonValue.Arr ?: return null
        return SetupResponse(
            ok = obj.bool("ok"),
            action = obj.str("action"),
            dryRun = obj.bool("dryRun"),
            binaryPath = obj.str("binaryPath"),
            summary = obj.str("summary"),
            agents = agentsVal.items.mapNotNull { item ->
                val a = item as? JsonValue.Obj ?: return@mapNotNull null
                SetupAgentResult(
                    agent = a.str("agent"),
                    hookInstalled = a.bool("hookInstalled"),
                    skillInstalled = a.bool("skillInstalled"),
                    skipped = a.bool("skipped"),
                    configPath = a.str("configPath"),
                    note = a.str("note")
                )
            }
        )
    }

    fun parseQueueActionResponse(raw: String): QueueActionResponse? {
        val obj = parse(raw) as? JsonValue.Obj ?: return null
        return QueueActionResponse(
            action = obj.str("action"),
            ok = obj.bool("ok"),
            id = obj.long("id"),
            label = obj.str("label"),
            position = obj.int("position"),
            granted = obj.bool("granted"),
            forced = obj.bool("forced"),
            alreadyRunning = obj.bool("alreadyRunning"),
            alreadyFinished = obj.bool("alreadyFinished"),
            terminalState = obj.str("terminalState"),
            outcome = obj.str("outcome"),
            message = obj.str("message")
        )
    }

    private fun decodeHolder(obj: JsonValue.Obj?): HolderView? {
        if (obj == null) return null
        return HolderView(
            id = obj.long("id"),
            label = obj.str("label"),
            key = obj.str("key"),
            source = obj.str("source"),
            priority = obj.str("priority"),
            estimateMB = obj.int("estimateMB"),
            currentMB = obj.int("currentMB"),
            estimateSource = obj.str("estimateSource"),
            pid = obj.int("pid"),
            since = obj.str("since"),
            elapsedSec = obj.int("elapsedSec"),
            avgDurationMs = obj.long("avgDurationMs"),
            inheritedFrom = obj.str("inheritedFrom"),
            forced = obj.bool("forced"),
            nonBlocking = obj.bool("nonBlocking")
        )
    }

    private fun decodeLease(obj: JsonValue.Obj?): LeaseView? {
        if (obj == null) return null
        return LeaseView(
            id = obj.long("id"),
            label = obj.str("label"),
            source = obj.str("source"),
            weightMB = obj.int("weightMB"),
            sessionId = obj.str("sessionId"),
            since = obj.str("since"),
            expiresAt = obj.str("expiresAt"),
            heldSec = obj.int("heldSec"),
            expiresInSec = obj.int("expiresInSec"),
            shadow = obj.bool("shadow"),
            forced = obj.bool("forced"),
            nonBlocking = obj.bool("nonBlocking")
        )
    }

    private fun decodeWaiter(obj: JsonValue.Obj?): WaiterSnapshot? {
        if (obj == null) return null
        return WaiterSnapshot(
            position = obj.int("position"),
            label = obj.str("label"),
            priority = obj.str("priority", "interactive"),
            source = obj.str("source"),
            estimateMB = obj.int("estimateMB"),
            estimateSource = obj.str("estimateSource"),
            queuedAt = obj.str("queuedAt"),
            reason = obj.str("reason"),
            etaSec = obj.int("etaSec"),
            id = obj.long("id"),
            mode = obj.str("mode"),
            pid = obj.int("pid"),
            promoted = obj.bool("promoted")
        )
    }

    private fun decodeRunningProcess(obj: JsonValue.Obj?): RunningProcess? {
        if (obj == null) return null
        return RunningProcess(
            pid = obj.int("pid"),
            elapsed = obj.str("elapsed"),
            command = obj.str("command")
        )
    }

    private fun decodeComposeProject(obj: JsonValue.Obj?): ComposeProject? {
        if (obj == null) return null
        return ComposeProject(
            project = obj.str("project"),
            containers = obj.int("containers"),
            oldestStatus = obj.str("oldestStatus")
        )
    }

    private fun decodeLearnedKey(obj: JsonValue.Obj?): LearnedKeyStat? {
        if (obj == null) return null
        return LearnedKeyStat(
            key = obj.str("key"),
            display = obj.str("display"),
            label = obj.str("label"),
            sampleCount = obj.int("sampleCount"),
            estimateMB = obj.int("estimateMB"),
            estimateSource = obj.str("estimateSource"),
            lastPeakMB = obj.int("lastPeakMB"),
            avgDurationMs = obj.long("avgDurationMs"),
            lastSeen = obj.str("lastSeen")
        )
    }

    private fun decodeTelemetryEntry(obj: JsonValue.Obj?): TelemetryEntry? {
        if (obj == null) return null
        return TelemetryEntry(
            timestamp = obj.str("timestamp"),
            label = obj.str("label"),
            key = obj.str("key"),
            cmdClass = obj.str("class"),
            policy = obj.str("policy"),
            estimateMB = obj.int("estimateMB"),
            estimateSource = obj.str("estimateSource"),
            learnedEstimateMB = obj.int("learnedEstimateMB"),
            staticEstimateMB = obj.int("staticEstimateMB"),
            peakMB = obj.int("peakMB"),
            waitMs = obj.long("waitMs"),
            durationMs = obj.long("durationMs"),
            exitCode = obj.int("exitCode"),
            outcome = obj.str("outcome"),
            inherited = obj.bool("inherited"),
            forced = obj.bool("forced"),
            pressureAtStart = obj.str("pressureAtStart"),
            pressureAtEnd = obj.str("pressureAtEnd")
        )
    }

    private fun decodeShadowEntry(obj: JsonValue.Obj?): ShadowEntry? {
        if (obj == null) return null
        return ShadowEntry(
            timestamp = obj.str("timestamp"),
            label = obj.str("label"),
            key = obj.str("key"),
            cmdClass = obj.str("class"),
            heavyRunWeightMB = obj.int("heavyRunWeightMB"),
            heavyRunWaitMs = obj.long("heavyRunWaitMs"),
            berthEstimateMB = obj.int("berthEstimateMB"),
            berthEstimateSource = obj.str("berthEstimateSource"),
            berthWouldAdmit = obj.bool("berthWouldAdmit"),
            berthWaitReason = obj.str("berthWaitReason"),
            peakMB = obj.int("peakMB"),
            durationMs = obj.long("durationMs"),
            outcome = obj.str("outcome"),
            pressureAtStart = obj.str("pressureAtStart"),
            pressureAtEnd = obj.str("pressureAtEnd")
        )
    }

    private fun JsonValue.Obj.str(key: String, default: String = ""): String =
        (fields[key] as? JsonValue.Str)?.value ?: default

    private fun JsonValue.Obj.int(key: String, default: Int = 0): Int =
        (fields[key] as? JsonValue.Num)?.asInt(default) ?: default

    private fun JsonValue.Obj.long(key: String, default: Long = 0L): Long =
        (fields[key] as? JsonValue.Num)?.asLong(default) ?: default

    private fun JsonValue.Obj.double(key: String, default: Double = 0.0): Double =
        (fields[key] as? JsonValue.Num)?.asDouble(default) ?: default

    private fun JsonValue.Obj.bool(key: String, default: Boolean = false): Boolean =
        (fields[key] as? JsonValue.Bool)?.value ?: default

    private fun JsonValue.Obj.obj(key: String): JsonValue.Obj? =
        fields[key] as? JsonValue.Obj

    private fun JsonValue.Obj.arr(key: String): List<JsonValue> =
        (fields[key] as? JsonValue.Arr)?.items ?: emptyList()

    private class Reader(private val input: String) {
        private var pos = 0

        fun hasMore(): Boolean = pos < input.length

        fun skipWhitespace() {
            while (pos < input.length && input[pos] in " \t\r\n") {
                pos++
            }
        }

        fun readValue(): JsonValue {
            skipWhitespace()
            if (pos >= input.length) throw IllegalArgumentException("Unexpected EOF")
            return when (input[pos]) {
                '{' -> readObject()
                '[' -> readArray()
                '"' -> JsonValue.Str(readString())
                't' -> {
                    expectLiteral("true")
                    JsonValue.Bool(true)
                }
                'f' -> {
                    expectLiteral("false")
                    JsonValue.Bool(false)
                }
                'n' -> {
                    expectLiteral("null")
                    JsonValue.Null
                }
                '-', in '0'..'9' -> readNumber()
                else -> throw IllegalArgumentException("Unexpected char '${input[pos]}' at $pos")
            }
        }

        private fun readObject(): JsonValue.Obj {
            pos++ // '{'
            skipWhitespace()
            val map = LinkedHashMap<String, JsonValue>()
            if (pos < input.length && input[pos] == '}') {
                pos++
                return JsonValue.Obj(map)
            }
            while (true) {
                skipWhitespace()
                if (pos >= input.length || input[pos] != '"') {
                    throw IllegalArgumentException("Expected object key at $pos")
                }
                val key = readString()
                skipWhitespace()
                if (pos >= input.length || input[pos] != ':') {
                    throw IllegalArgumentException("Expected ':' at $pos")
                }
                pos++
                val value = readValue()
                map[key] = value
                skipWhitespace()
                if (pos >= input.length) throw IllegalArgumentException("Unterminated object")
                when (input[pos]) {
                    ',' -> pos++
                    '}' -> {
                        pos++
                        return JsonValue.Obj(map)
                    }
                    else -> throw IllegalArgumentException("Expected ',' or '}' at $pos")
                }
            }
        }

        private fun readArray(): JsonValue.Arr {
            pos++ // '['
            skipWhitespace()
            val list = ArrayList<JsonValue>()
            if (pos < input.length && input[pos] == ']') {
                pos++
                return JsonValue.Arr(list)
            }
            while (true) {
                list.add(readValue())
                skipWhitespace()
                if (pos >= input.length) throw IllegalArgumentException("Unterminated array")
                when (input[pos]) {
                    ',' -> pos++
                    ']' -> {
                        pos++
                        return JsonValue.Arr(list)
                    }
                    else -> throw IllegalArgumentException("Expected ',' or ']' at $pos")
                }
            }
        }

        private fun readString(): String {
            pos++ // '"'
            val sb = StringBuilder()
            while (pos < input.length) {
                val ch = input[pos++]
                when (ch) {
                    '"' -> return sb.toString()
                    '\\' -> {
                        if (pos >= input.length) throw IllegalArgumentException("Unterminated escape")
                        when (val esc = input[pos++]) {
                            '"' -> sb.append('"')
                            '\\' -> sb.append('\\')
                            '/' -> sb.append('/')
                            'b' -> sb.append('\b')
                            'f' -> sb.append('\u000C')
                            'n' -> sb.append('\n')
                            'r' -> sb.append('\r')
                            't' -> sb.append('\t')
                            'u' -> {
                                if (pos + 4 > input.length) throw IllegalArgumentException("Short \\u escape")
                                val hex = input.substring(pos, pos + 4)
                                val code = hex.toIntOrNull(16)
                                    ?: throw IllegalArgumentException("Invalid \\u escape: $hex")
                                sb.append(code.toChar())
                                pos += 4
                            }
                            else -> throw IllegalArgumentException("Invalid escape \\$esc")
                        }
                    }
                    else -> sb.append(ch)
                }
            }
            throw IllegalArgumentException("Unterminated string")
        }

        private fun readNumber(): JsonValue.Num {
            val start = pos
            if (input[pos] == '-') pos++
            if (pos >= input.length || input[pos] !in '0'..'9') {
                throw IllegalArgumentException("Invalid number at $start")
            }
            while (pos < input.length && input[pos] in '0'..'9') pos++
            if (pos < input.length && input[pos] == '.') {
                pos++
                if (pos >= input.length || input[pos] !in '0'..'9') {
                    throw IllegalArgumentException("Invalid fraction at $pos")
                }
                while (pos < input.length && input[pos] in '0'..'9') pos++
            }
            if (pos < input.length && (input[pos] == 'e' || input[pos] == 'E')) {
                pos++
                if (pos < input.length && (input[pos] == '+' || input[pos] == '-')) pos++
                if (pos >= input.length || input[pos] !in '0'..'9') {
                    throw IllegalArgumentException("Invalid exponent at $pos")
                }
                while (pos < input.length && input[pos] in '0'..'9') pos++
            }
            return JsonValue.Num(input.substring(start, pos))
        }

        private fun expectLiteral(lit: String) {
            if (!input.startsWith(lit, pos)) {
                throw IllegalArgumentException("Expected '$lit' at $pos")
            }
            pos += lit.length
        }
    }
}
