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
    companion object {
        const val CLI_TIMEOUT_MS = 8_000L
        const val ACTION_TIMEOUT_MS = 30_000L
        private const val MAX_OUTPUT_BYTES = 4 * 1024 * 1024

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

    fun fetchStats(binaryPath: String, configuredBerthHome: String = ""): StatsResponse? {
        return try {
            val res = execFn(binaryPath, listOf("stats", "--json", "--limit", "200"), buildExecEnv(configuredBerthHome), CLI_TIMEOUT_MS)
            if (res.exitCode == 0) BerthJsonParser.parseStatsResponse(res.stdout) else null
        } catch (_: Exception) {
            null
        }
    }

    fun fetchDoctor(binaryPath: String, configuredBerthHome: String = ""): DoctorResponse? {
        return try {
            val res = execFn(binaryPath, listOf("doctor", "--json"), buildExecEnv(configuredBerthHome), CLI_TIMEOUT_MS)
            if (res.exitCode == 0 || res.exitCode == 1) {
                BerthJsonParser.parseDoctorResponse(res.stdout)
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
