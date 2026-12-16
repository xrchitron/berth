package com.github.xrchitron.berth

import java.net.URI
import java.net.http.HttpClient
import java.net.http.HttpRequest
import java.net.http.HttpResponse
import java.nio.charset.StandardCharsets
import java.nio.file.Files
import java.nio.file.Path
import java.nio.file.StandardCopyOption
import java.nio.file.attribute.PosixFilePermissions
import java.security.MessageDigest
import java.security.SecureRandom
import java.time.Duration
import java.util.Locale

data class PlatformTarget(
    val os: String,
    val arch: String
)

class HttpBytesResponse(
    val statusCode: Int,
    val body: ByteArray
) {
    val isOk: Boolean get() = statusCode in 200..299
}

typealias HttpFetcher = (String) -> HttpBytesResponse

object BerthBinaryInstaller {
    private val CHECKSUM_LINE = Regex("^([a-fA-F0-9]{64})\\s+\\*?(.+)$")
    private val SHA256_HEX = Regex("^[a-f0-9]{64}$")
    private val random = SecureRandom()

    private val defaultClient: HttpClient by lazy {
        HttpClient.newBuilder()
            .followRedirects(HttpClient.Redirect.NORMAL)
            .connectTimeout(Duration.ofSeconds(15))
            .build()
    }

    fun defaultFetcher(url: String): HttpBytesResponse {
        val req = HttpRequest.newBuilder()
            .uri(URI.create(url))
            .timeout(Duration.ofSeconds(30))
            .header("User-Agent", "berth-jetbrains-plugin/$PLUGIN_VERSION")
            .GET()
            .build()
        val res = defaultClient.send(req, HttpResponse.BodyHandlers.ofByteArray())
        return HttpBytesResponse(res.statusCode(), res.body())
    }

    fun normalizeOsName(osName: String = System.getProperty("os.name", "")): String {
        val lower = osName.lowercase(Locale.US)
        return when {
            lower.contains("mac") || lower.contains("darwin") -> "darwin"
            lower.contains("linux") -> "linux"
            lower.contains("win") -> "windows"
            else -> lower
        }
    }

    fun normalizeArchName(osArch: String = System.getProperty("os.arch", "")): String {
        val lower = osArch.lowercase(Locale.US)
        return when (lower) {
            "aarch64", "arm64" -> "arm64"
            "x86_64", "amd64", "x64" -> "amd64"
            else -> lower
        }
    }

    fun resolvePlatformTarget(
        osName: String = System.getProperty("os.name", ""),
        osArch: String = System.getProperty("os.arch", "")
    ): PlatformTarget? {
        val os = normalizeOsName(osName)
        if (os != "darwin" && os != "linux") return null
        val arch = normalizeArchName(osArch)
        if (arch != "arm64" && arch != "amd64") return null
        return PlatformTarget(os, arch)
    }

    fun resolveBerthHome(
        env: Map<String, String> = System.getenv(),
        osName: String = System.getProperty("os.name", ""),
        userHome: String = System.getProperty("user.home", ""),
        explicitOverride: String = ""
    ): String {
        val override = explicitOverride.trim()
        if (override.isNotEmpty()) return override
        val envHome = env["BERTH_HOME"]?.trim().orEmpty()
        if (envHome.isNotEmpty()) return envHome
        if (normalizeOsName(osName) == "darwin") {
            return Path.of(userHome, "Library", "Application Support", "berth").toString()
        }
        val xdg = env["XDG_DATA_HOME"]?.trim().orEmpty()
        if (xdg.isNotEmpty()) {
            return Path.of(xdg, "berth").toString()
        }
        return Path.of(userHome, ".local", "share", "berth").toString()
    }

    fun binaryAssetName(version: String, target: PlatformTarget): String {
        val clean = version.trim().removePrefix("v")
        return "berth_${clean}_${target.os}_${target.arch}"
    }

    fun parseChecksums(text: String): Map<String, String> {
        val result = LinkedHashMap<String, String>()
        for (rawLine in text.lineSequence()) {
            val line = rawLine.trim()
            if (line.isEmpty()) continue
            val match = CHECKSUM_LINE.matchEntire(line) ?: continue
            val hex = match.groupValues[1].lowercase(Locale.US)
            val name = match.groupValues[2].trim()
            result[name] = hex
        }
        return result
    }

    fun computeSha256Hex(bytes: ByteArray): String {
        val digest = MessageDigest.getInstance("SHA-256").digest(bytes)
        val sb = StringBuilder(digest.size * 2)
        for (b in digest) {
            sb.append(String.format(Locale.US, "%02x", b))
        }
        return sb.toString()
    }

    fun verifySha256(bytes: ByteArray, expectedHex: String): Boolean {
        val normalized = expectedHex.trim().lowercase(Locale.US)
        if (!SHA256_HEX.matches(normalized)) return false
        val actual = computeSha256Hex(bytes)
        return MessageDigest.isEqual(
            actual.toByteArray(StandardCharsets.US_ASCII),
            normalized.toByteArray(StandardCharsets.US_ASCII)
        )
    }

    fun installBerthBinary(
        version: String = PLUGIN_VERSION,
        baseUrl: String = DEFAULT_RELEASE_BASE_URL,
        osName: String = System.getProperty("os.name", ""),
        osArch: String = System.getProperty("os.arch", ""),
        env: Map<String, String> = System.getenv(),
        userHome: String = System.getProperty("user.home", ""),
        berthHomeOverride: String = "",
        fetcher: HttpFetcher = ::defaultFetcher
    ): InstallResult {
        val cleanVersion = version.trim().removePrefix("v")
        val target = resolvePlatformTarget(osName, osArch)
            ?: throw IllegalStateException(
                "Unsupported platform ${normalizeOsName(osName)}/${normalizeArchName(osArch)}; Berth supports macOS and Linux."
            )

        val releaseUrl = "${baseUrl.trimEnd('/')}/v$cleanVersion"
        val assetName = binaryAssetName(cleanVersion, target)
        val checksumsUrl = "$releaseUrl/checksums.txt"
        val binaryUrl = "$releaseUrl/$assetName"

        val checksumsResp = fetcher(checksumsUrl)
        if (!checksumsResp.isOk) {
            throw IllegalStateException("Failed to fetch checksums.txt (HTTP ${checksumsResp.statusCode}).")
        }
        val checksums = parseChecksums(String(checksumsResp.body, StandardCharsets.UTF_8))
        val expectedSha = checksums[assetName]
            ?: throw IllegalStateException("checksums.txt does not contain an entry for $assetName.")

        val binaryResp = fetcher(binaryUrl)
        if (!binaryResp.isOk) {
            throw IllegalStateException("Failed to download $assetName (HTTP ${binaryResp.statusCode}).")
        }
        val bytes = binaryResp.body
        if (bytes.isEmpty()) {
            throw IllegalStateException("Downloaded binary $assetName is empty.")
        }
        if (!verifySha256(bytes, expectedSha)) {
            throw IllegalStateException("SHA-256 verification failed for $assetName; installation aborted.")
        }

        val berthHome = resolveBerthHome(env, osName, userHome, berthHomeOverride)
        val binDir = Path.of(berthHome, "bin")
        Files.createDirectories(binDir)

        val finalPath = binDir.resolve("berth")
        val nonce = ByteArray(6).also { random.nextBytes(it) }.joinToString("") {
            String.format(Locale.US, "%02x", it)
        }
        val tmpPath = binDir.resolve(".berth.tmp.${ProcessHandle.current().pid()}.$nonce")

        try {
            Files.write(tmpPath, bytes)
            runCatching {
                Files.setPosixFilePermissions(tmpPath, PosixFilePermissions.fromString("rwxr-xr-x"))
            }.onFailure {
                tmpPath.toFile().setExecutable(true, false)
            }
            try {
                Files.move(tmpPath, finalPath, StandardCopyOption.ATOMIC_MOVE, StandardCopyOption.REPLACE_EXISTING)
            } catch (_: Exception) {
                Files.move(tmpPath, finalPath, StandardCopyOption.REPLACE_EXISTING)
            }
        } catch (err: Throwable) {
            runCatching { Files.deleteIfExists(tmpPath) }
            throw err
        }

        return InstallResult(
            binaryPath = finalPath.toString(),
            version = cleanVersion,
            sha256 = expectedSha,
            assetName = assetName
        )
    }
}
