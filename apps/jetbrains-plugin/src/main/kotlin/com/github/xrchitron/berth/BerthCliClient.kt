package com.github.xrchitron.berth

import java.io.File
import java.io.InputStream
import java.nio.charset.StandardCharsets
import java.nio.file.Files
import java.nio.file.Path
import java.util.concurrent.TimeUnit

data class ExecResult(
    val stdout: String,
    val stderr: String,
    val exitCode: Int
)

class BerthCliClient(
    private val env: Map<String, String> = System.getenv(),
    private val osName: String = System.getProperty("os.name", ""),
    private val osArch: String = System.getProperty("os.arch", ""),
    private val userHome: String = System.getProperty("user.home", ""),
    private val isExecutableFn: (String) -> Boolean = ::defaultIsExecutable,
    private val execFn: (String, List<String>, Map<String, String>, Long) -> ExecResult = ::defaultExec
) {
    private data class StatsLimitCacheKey(
        val binaryPath: String,
        val version: String?
    )

    @Volatile
    private var lastInspectedVersionByPath: Pair<String, String?>? = null

    @Volatile
    private var statsLimitUnsupportedFor: StatsLimitCacheKey? = null

    companion object {
        const val CLI_TIMEOUT_MS = 8_000L
        const val ACTION_TIMEOUT_MS = 30_000L
        private const val STATS_LEARNED_LIMIT_COUNT = 200
        private const val STATS_LEARNED_LIMIT = "200"
        private const val MAX_OUTPUT_BYTES = 4 * 1024 * 1024
        private val UNSUPPORTED_LIMIT_PATTERN = Regex(
            "(flag provided but not defined|unknown (flag|option)|unexpected argument|unrecognized option)[^\\n]*limit",
            RegexOption.IGNORE_CASE
        )
        private val INVALID_LIMIT_VALUE_PATTERN = Regex(
            "invalid --limit|--limit requires",
            RegexOption.IGNORE_CASE
        )

        internal fun isExplicitStatsLimitError(res: ExecResult): Boolean {
            val combined = "${res.stderr}\n${res.stdout}"
            return UNSUPPORTED_LIMIT_PATTERN.containsMatchIn(combined)
        }

        internal fun isUnsupportedStatsLimitError(res: ExecResult): Boolean {
            if (res.exitCode == 0) return false
            if (isExplicitStatsLimitError(res)) return true
            val combined = "${res.stderr}\n${res.stdout}"
            return res.exitCode == 2 && !INVALID_LIMIT_VALUE_PATTERN.containsMatchIn(combined)
        }

        fun defaultIsExecutable(filePath: String): Boolean {
            return try {
                val p = Path.of(filePath)
                Files.isRegularFile(p) && Files.isExecutable(p)
            } catch (_: Exception) {
                false
            }
        }

        fun defaultExec(
            binary: String,
            args: List<String>,
            envOverrides: Map<String, String>,
            timeoutMs: Long
        ): ExecResult {
            val cmd = ArrayList<String>(args.size + 1)
            cmd.add(binary)
            cmd.addAll(args)

            val pb = ProcessBuilder(cmd)
            pb.environment().putAll(envOverrides)
            val process = pb.start()

            var stdout = ""
            var stderr = ""
            val outThread = Thread { stdout = readBounded(process.inputStream) }.apply { isDaemon = true; start() }
            val errThread = Thread { stderr = readBounded(process.errorStream) }.apply { isDaemon = true; start() }

            val finished = process.waitFor(timeoutMs, TimeUnit.MILLISECONDS)
            if (!finished) {
                process.destroyForcibly()
                outThread.join(500)
                errThread.join(500)
                throw IllegalStateException("Command timed out after ${timeoutMs}ms: $binary ${args.joinToString(" ")}")
            }
            outThread.join(1000)
            errThread.join(1000)
            return ExecResult(stdout = stdout, stderr = stderr, exitCode = process.exitValue())
        }

        private fun readBounded(stream: InputStream): String {
            val buf = ByteArray(8192)
            val out = java.io.ByteArrayOutputStream()
            var total = 0
            while (true) {
                val n = stream.read(buf)
                if (n <= 0) break
                val keep = minOf(n, MAX_OUTPUT_BYTES - total)
                if (keep > 0) {
                    out.write(buf, 0, keep)
                    total += keep
                }
            }
            return out.toString(StandardCharsets.UTF_8)
        }
    }

    fun resolveBerthHome(configuredBerthHome: String = ""): String =
        BerthBinaryInstaller.resolveBerthHome(env, osName, userHome, configuredBerthHome)

    private fun gopathBinDirs(): List<String> {
        val gopath = env["GOPATH"]?.trim().orEmpty()
        if (gopath.isEmpty()) return emptyList()
        return gopath.split(File.pathSeparatorChar)
            .map { it.trim() }
            .filter { it.isNotEmpty() }
            .map { Path.of(it, "bin").toString() }
    }

    fun candidateBinaryPaths(
        configuredBinaryPath: String = "",
        configuredBerthHome: String = ""
    ): List<String> {
        val berthHome = resolveBerthHome(configuredBerthHome)
        val candidates = LinkedHashSet<String>()

        val custom = configuredBinaryPath.trim()
        if (custom.isNotEmpty()) {
            candidates.add(custom)
        }

        candidates.add(Path.of(berthHome, "bin", "berth").toString())

        val pathEnv = env["PATH"].orEmpty()
        for (dir in pathEnv.split(File.pathSeparatorChar)) {
            val trimmed = dir.trim()
            if (trimmed.isNotEmpty()) {
                candidates.add(Path.of(trimmed, "berth").toString())
            }
        }

        candidates.add(Path.of(userHome, ".local", "bin", "berth").toString())
        candidates.add("/opt/homebrew/bin/berth")
        candidates.add("/usr/local/bin/berth")
        candidates.add("/home/linuxbrew/.linuxbrew/bin/berth")
        for (goBin in gopathBinDirs()) {
            candidates.add(Path.of(goBin, "berth").toString())
        }
        candidates.add(Path.of(userHome, "go", "bin", "berth").toString())

        return candidates.toList()
    }

    fun findBerthBinary(
        configuredBinaryPath: String = "",
        configuredBerthHome: String = ""
    ): String? {
        for (candidate in candidateBinaryPaths(configuredBinaryPath, configuredBerthHome)) {
            if (isExecutableFn(candidate)) {
                return candidate
            }
        }
        return null
    }

    fun buildExecEnv(configuredBerthHome: String = ""): Map<String, String> {
        val berthHome = resolveBerthHome(configuredBerthHome)
        val result = LinkedHashMap<String, String>(env)
        val effectiveHome = result["HOME"]?.takeIf { it.isNotBlank() } ?: userHome
        if (effectiveHome.isNotBlank()) {
            result["HOME"] = effectiveHome
        }
        result["BERTH_HOME"] = berthHome

        val pathEntries = LinkedHashSet<String>()
        pathEntries.add(Path.of(berthHome, "bin").toString())
        for (dir in env["PATH"].orEmpty().split(File.pathSeparatorChar)) {
            val trimmed = dir.trim()
            if (trimmed.isNotEmpty()) {
                pathEntries.add(trimmed)
            }
        }
        if (effectiveHome.isNotBlank()) {
            pathEntries.add(Path.of(effectiveHome, ".local", "bin").toString())
        }
        pathEntries.add("/opt/homebrew/bin")
        pathEntries.add("/usr/local/bin")
        pathEntries.add("/home/linuxbrew/.linuxbrew/bin")
        pathEntries.addAll(gopathBinDirs())
        if (effectiveHome.isNotBlank()) {
            pathEntries.add(Path.of(effectiveHome, "go", "bin").toString())
        }
        result["PATH"] = pathEntries.joinToString(File.pathSeparator)
        return result
    }

    fun inspectBinary(
        binaryPath: String?,
        configuredBerthHome: String = ""
    ): BinaryState {
        val berthHome = resolveBerthHome(configuredBerthHome)
        val normOs = BerthBinaryInstaller.normalizeOsName(osName)
        val normArch = BerthBinaryInstaller.normalizeArchName(osArch)
        val target = BerthBinaryInstaller.resolvePlatformTarget(osName, osArch)

        if (target == null) {
            return BinaryState(
                status = BinaryStatus.UNSUPPORTED,
                path = binaryPath,
                version = null,
                expectedVersion = PLUGIN_VERSION,
                platform = normOs,
                arch = normArch,
                berthHome = berthHome
            )
        }
        if (binaryPath.isNullOrBlank()) {
            statsLimitUnsupportedFor = null
            return BinaryState(
                status = BinaryStatus.MISSING,
                path = null,
                version = null,
                expectedVersion = PLUGIN_VERSION,
                platform = normOs,
                arch = normArch,
                berthHome = berthHome
            )
        }

        val execEnv = buildExecEnv(configuredBerthHome)
        val version = try {
            val res = execFn(binaryPath, listOf("version", "--json"), execEnv, CLI_TIMEOUT_MS)
            if (res.exitCode == 0) {
                BerthJsonParser.parseVersionInfo(res.stdout)?.version ?: res.stdout.trim().ifEmpty { null }
            } else {
                null
            }
        } catch (_: Exception) {
            null
        }

        lastInspectedVersionByPath = Pair(binaryPath, version)
        val cachedUnsupported = statsLimitUnsupportedFor
        if (cachedUnsupported != null &&
            cachedUnsupported.binaryPath == binaryPath &&
            cachedUnsupported.version != null &&
            version != null &&
            cachedUnsupported.version != version
        ) {
            statsLimitUnsupportedFor = null
        }

        val cmp = compareVersions(version, PLUGIN_VERSION)
        val status = if (version != null && cmp < 0) BinaryStatus.OUTDATED else BinaryStatus.READY
        return BinaryState(
            status = status,
            path = binaryPath,
            version = version,
            expectedVersion = PLUGIN_VERSION,
            platform = normOs,
            arch = normArch,
            berthHome = berthHome
        )
    }

    fun fetchStatus(binaryPath: String, configuredBerthHome: String = ""): Pair<StatusResponse?, String?> {
        return try {
            val res = execFn(binaryPath, listOf("status", "--json"), buildExecEnv(configuredBerthHome), CLI_TIMEOUT_MS)
            if (res.exitCode != 0) {
                Pair(null, res.stderr.trim().ifEmpty { "berth status exited with code ${res.exitCode}" })
            } else {
                val parsed = BerthJsonParser.parseStatusResponse(res.stdout)
                if (parsed != null) Pair(parsed, null) else Pair(null, "berth status returned invalid JSON")
            }
        } catch (err: Exception) {
            Pair(null, err.message ?: err.toString())
        }
    }

    private fun parseBoundedStats(raw: String): StatsResponse? {
        val parsed = BerthJsonParser.parseStatsResponse(raw) ?: return null
        return if (parsed.learned.size > STATS_LEARNED_LIMIT_COUNT) {
            parsed.copy(
                learned = parsed.learned.take(STATS_LEARNED_LIMIT_COUNT),
                learnedTotalCount = parsed.learnedTotalCount
            )
        } else {
            parsed
        }
    }

    fun fetchStats(binaryPath: String, configuredBerthHome: String = ""): StatsResponse? {
        return try {
            val execEnv = buildExecEnv(configuredBerthHome)
            val knownVersion = lastInspectedVersionByPath?.takeIf { it.first == binaryPath }?.second
            val cached = statsLimitUnsupportedFor
            val skipLimit = cached != null &&
                cached.binaryPath == binaryPath &&
                (cached.version == null || knownVersion == null || cached.version == knownVersion)

            if (!skipLimit && cached != null) {
                statsLimitUnsupportedFor = null
            }

            if (skipLimit) {
                val res = execFn(binaryPath, listOf("stats", "--json"), execEnv, CLI_TIMEOUT_MS)
                return if (res.exitCode == 0) parseBoundedStats(res.stdout) else null
            }

            val res = execFn(
                binaryPath,
                listOf("stats", "--json", "--limit", STATS_LEARNED_LIMIT),
                execEnv,
                CLI_TIMEOUT_MS
            )
            if (res.exitCode == 0) {
                return BerthJsonParser.parseStatsResponse(res.stdout)
            }
            if (isUnsupportedStatsLimitError(res)) {
                val fallback = execFn(binaryPath, listOf("stats", "--json"), execEnv, CLI_TIMEOUT_MS)
                if (isExplicitStatsLimitError(res) || fallback.exitCode == 0) {
                    statsLimitUnsupportedFor = StatsLimitCacheKey(binaryPath, knownVersion)
                }
                return if (fallback.exitCode == 0) parseBoundedStats(fallback.stdout) else null
            }
            null
        } catch (_: Exception) {
            null
        }
    }

    fun fetchDoctor(binaryPath: String, configuredBerthHome: String = ""): DoctorResponse? {
        return try {
            val res = execFn(binaryPath, listOf("doctor", "--json"), buildExecEnv(configuredBerthHome), CLI_TIMEOUT_MS)
            if (res.exitCode == 0 || res.exitCode == 1) {
                val parsed = BerthJsonParser.parseDoctorResponse(res.stdout)
                val cached = statsLimitUnsupportedFor
                if (parsed != null &&
                    parsed.version.isNotBlank() &&
                    cached != null &&
                    cached.binaryPath == binaryPath &&
                    cached.version != null &&
                    cached.version != parsed.version
                ) {
                    statsLimitUnsupportedFor = null
                }
                parsed
            } else {
                null
            }
        } catch (_: Exception) {
            null
        }
    }

    fun runSetup(binaryPath: String, remove: Boolean, configuredBerthHome: String = ""): Pair<SetupResponse?, ExecResult> {
        val args = if (remove) listOf("setup", "--remove", "--json") else listOf("setup", "--json")
        val res = execFn(binaryPath, args, buildExecEnv(configuredBerthHome), ACTION_TIMEOUT_MS)
        return Pair(BerthJsonParser.parseSetupResponse(res.stdout), res)
    }

    fun runReleaseLease(
        binaryPath: String,
        label: String,
        shadow: Boolean,
        configuredBerthHome: String = ""
    ): ExecResult {
        val args = if (shadow) {
            listOf("observe", "--shadow-release", "--label", label)
        } else {
            listOf("release", "--label", label)
        }
        return execFn(binaryPath, args, buildExecEnv(configuredBerthHome), ACTION_TIMEOUT_MS)
    }

    fun runResetStats(binaryPath: String, configuredBerthHome: String = ""): ExecResult =
        execFn(binaryPath, listOf("stats", "--reset", "--json"), buildExecEnv(configuredBerthHome), ACTION_TIMEOUT_MS)

    fun runQueueBump(
        binaryPath: String,
        waiterId: Long,
        configuredBerthHome: String = ""
    ): Pair<QueueActionResponse?, ExecResult> {
        val res = execFn(
            binaryPath,
            listOf("queue", "bump", "--id", waiterId.toString(), "--json"),
            buildExecEnv(configuredBerthHome),
            ACTION_TIMEOUT_MS
        )
        return Pair(BerthJsonParser.parseQueueActionResponse(res.stdout), res)
    }

    fun runQueueForce(
        binaryPath: String,
        waiterId: Long,
        configuredBerthHome: String = ""
    ): Pair<QueueActionResponse?, ExecResult> {
        val res = execFn(
            binaryPath,
            listOf("queue", "force", "--id", waiterId.toString(), "--json"),
            buildExecEnv(configuredBerthHome),
            ACTION_TIMEOUT_MS
        )
        return Pair(BerthJsonParser.parseQueueActionResponse(res.stdout), res)
    }
}
