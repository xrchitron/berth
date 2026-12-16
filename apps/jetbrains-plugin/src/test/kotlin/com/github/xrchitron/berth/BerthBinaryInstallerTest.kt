package com.github.xrchitron.berth

import org.junit.jupiter.api.Assertions.assertArrayEquals
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertFalse
import org.junit.jupiter.api.Assertions.assertNull
import org.junit.jupiter.api.Assertions.assertThrows
import org.junit.jupiter.api.Assertions.assertTrue
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.io.TempDir
import java.io.File
import java.nio.charset.StandardCharsets
import java.nio.file.Files
import java.nio.file.Path

class BerthBinaryInstallerTest {

    @Test
    fun `resolves platform targets and BERTH_HOME on macOS and Linux`() {
        assertEquals(PlatformTarget("darwin", "arm64"), BerthBinaryInstaller.resolvePlatformTarget("Mac OS X", "aarch64"))
        assertEquals(PlatformTarget("linux", "amd64"), BerthBinaryInstaller.resolvePlatformTarget("Linux", "amd64"))
        assertNull(BerthBinaryInstaller.resolvePlatformTarget("Windows 11", "amd64"))

        assertEquals(
            Path.of("/Users/demo", "Library", "Application Support", "berth").toString(),
            BerthBinaryInstaller.resolveBerthHome(emptyMap(), "Mac OS X", "/Users/demo")
        )
        assertEquals(
            "/custom/home",
            BerthBinaryInstaller.resolveBerthHome(mapOf("BERTH_HOME" to "/env/home"), "Linux", "/home/demo", "/custom/home")
        )
    }

    @Test
    fun `installs binary atomically when SHA-256 matches`(@TempDir tmpDir: Path) {
        val fakeBin = "#!/bin/sh\necho ok\n".toByteArray(StandardCharsets.UTF_8)
        val digest = BerthBinaryInstaller.computeSha256Hex(fakeBin)
        val asset = "berth_0.1.0_darwin_arm64"
        val requested = mutableListOf<String>()

        val result = BerthBinaryInstaller.installBerthBinary(
            version = "0.1.0",
            osName = "Mac OS X",
            osArch = "aarch64",
            berthHomeOverride = tmpDir.toString(),
            fetcher = { url ->
                requested.add(url)
                if (url.endsWith("/checksums.txt")) {
                    HttpBytesResponse(200, "$digest  $asset\n".toByteArray(StandardCharsets.UTF_8))
                } else {
                    HttpBytesResponse(200, fakeBin)
                }
            }
        )

        val expectedPath = tmpDir.resolve("bin").resolve("berth")
        assertEquals(expectedPath.toString(), result.binaryPath)
        assertEquals(digest, result.sha256)
        assertEquals(
            listOf(
                "https://github.com/xrchitron/berth/releases/download/v0.1.0/checksums.txt",
                "https://github.com/xrchitron/berth/releases/download/v0.1.0/berth_0.1.0_darwin_arm64"
            ),
            requested
        )
        assertArrayEquals(fakeBin, Files.readAllBytes(expectedPath))
        assertTrue(Files.isExecutable(expectedPath))
    }

    @Test
    fun `aborts installation without writing binary on SHA-256 mismatch`(@TempDir tmpDir: Path) {
        val fakeBin = "tampered".toByteArray(StandardCharsets.UTF_8)
        val asset = "berth_0.1.0_linux_amd64"

        assertThrows(IllegalStateException::class.java) {
            BerthBinaryInstaller.installBerthBinary(
                version = "0.1.0",
                osName = "Linux",
                osArch = "amd64",
                berthHomeOverride = tmpDir.toString(),
                fetcher = { url ->
                    if (url.endsWith("/checksums.txt")) {
                        HttpBytesResponse(200, "${"a".repeat(64)}  $asset\n".toByteArray(StandardCharsets.UTF_8))
                    } else {
                        HttpBytesResponse(200, fakeBin)
                    }
                }
            )
        }

        assertFalse(Files.exists(tmpDir.resolve("bin").resolve("berth")))
    }

    @Test
    fun `propagates BERTH_HOME and GUI PATH fallbacks on macOS`() {
        val client = BerthCliClient(
            env = mapOf("PATH" to "/usr/bin:/bin"),
            osName = "Mac OS X",
            osArch = "aarch64",
            userHome = "/Users/demo"
        )
        val execEnv = client.buildExecEnv()
        val expectedHome = Path.of("/Users/demo", "Library", "Application Support", "berth").toString()
        assertEquals(expectedHome, execEnv["BERTH_HOME"])
        assertEquals("/Users/demo", execEnv["HOME"])

        val pathEntries = execEnv["PATH"].orEmpty().split(File.pathSeparatorChar)
        assertTrue(pathEntries.contains(Path.of(expectedHome, "bin").toString()))
        assertTrue(pathEntries.contains(Path.of("/Users/demo", ".local", "bin").toString()))
        assertTrue(pathEntries.contains("/opt/homebrew/bin"))
        assertTrue(pathEntries.contains("/usr/local/bin"))
    }
}
