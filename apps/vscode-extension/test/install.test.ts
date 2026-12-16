import * as assert from 'node:assert/strict'
import { mkdtemp, readFile, rm, stat } from 'node:fs/promises'
import * as os from 'node:os'
import * as path from 'node:path'
import { describe, it } from 'node:test'
import {
  binaryAssetName,
  computeSha256Hex,
  installBerthBinary,
  parseChecksums,
  resolveBerthHome,
  resolvePlatformTarget,
  verifySha256,
  type FetchLike
} from '../src/install'

describe('Berth binary installer', () => {
  it('resolves platform targets and BERTH_HOME across macOS and Linux', () => {
    assert.deepEqual(resolvePlatformTarget('darwin', 'arm64'), { os: 'darwin', arch: 'arm64' })
    assert.deepEqual(resolvePlatformTarget('linux', 'x64'), { os: 'linux', arch: 'amd64' })
    assert.equal(resolvePlatformTarget('win32', 'x64'), null)

    assert.equal(
      resolveBerthHome({}, 'darwin', '/Users/demo'),
      path.join('/Users/demo', 'Library', 'Application Support', 'berth')
    )
    assert.equal(
      resolveBerthHome({ XDG_DATA_HOME: '/xdg' }, 'linux', '/home/demo'),
      path.join('/xdg', 'berth')
    )
    assert.equal(
      resolveBerthHome({ BERTH_HOME: '/env/berth' }, 'linux', '/home/demo', '/custom/berth'),
      '/custom/berth'
    )
    assert.equal(binaryAssetName('v0.1.0', { os: 'darwin', arch: 'arm64' }), 'berth_0.1.0_darwin_arm64')
  })

  it('parses checksums.txt and verifies SHA-256 digests', () => {
    const payload = Buffer.from('#!/bin/sh\necho berth\n')
    const digest = computeSha256Hex(payload)
    const checksums = parseChecksums(`${digest}  berth_0.1.0_darwin_arm64\n${'a'.repeat(64)} *berth_0.1.0_linux_amd64\n`)

    assert.equal(checksums.get('berth_0.1.0_darwin_arm64'), digest)
    assert.equal(checksums.get('berth_0.1.0_linux_amd64'), 'a'.repeat(64))
    assert.equal(verifySha256(payload, digest), true)
    assert.equal(verifySha256(payload, '0'.repeat(64)), false)
    assert.equal(verifySha256(payload, 'not-a-sha'), false)
  })

  it('installs binary atomically with mode 0755 when SHA-256 matches', async () => {
    const tmpHome = await mkdtemp(path.join(os.tmpdir(), 'berth-vscode-install-'))
    try {
      const fakeBin = Buffer.from('#!/bin/sh\necho ok\n')
      const digest = computeSha256Hex(fakeBin)
      const asset = 'berth_0.1.0_darwin_arm64'
      const requestedUrls: string[] = []

      const fetchFn: FetchLike = async (url) => {
        requestedUrls.push(url)
        if (url.endsWith('/checksums.txt')) {
          return {
            ok: true,
            status: 200,
            text: async () => `${digest}  ${asset}\n`,
            arrayBuffer: async () => new ArrayBuffer(0)
          }
        }
        return {
          ok: true,
          status: 200,
          text: async () => '',
          arrayBuffer: async () =>
            fakeBin.buffer.slice(fakeBin.byteOffset, fakeBin.byteOffset + fakeBin.byteLength)
        }
      }

      const result = await installBerthBinary({
        version: '0.1.0',
        platform: 'darwin',
        arch: 'arm64',
        berthHomeOverride: tmpHome,
        fetchFn
      })

      assert.equal(result.binaryPath, path.join(tmpHome, 'bin', 'berth'))
      assert.equal(result.sha256, digest)
      assert.deepEqual(requestedUrls, [
        'https://github.com/xrchitron/berth/releases/download/v0.1.0/checksums.txt',
        'https://github.com/xrchitron/berth/releases/download/v0.1.0/berth_0.1.0_darwin_arm64'
      ])

      const written = await readFile(result.binaryPath)
      assert.deepEqual(written, fakeBin)
      const mode = (await stat(result.binaryPath)).mode & 0o777
      assert.equal(mode, 0o755)
    } finally {
      await rm(tmpHome, { recursive: true, force: true })
    }
  })

  it('aborts installation without writing binary when SHA-256 verification fails', async () => {
    const tmpHome = await mkdtemp(path.join(os.tmpdir(), 'berth-vscode-badsha-'))
    try {
      const fakeBin = Buffer.from('corrupted-binary')
      const asset = 'berth_0.1.0_linux_amd64'

      const fetchFn: FetchLike = async (url) => {
        if (url.endsWith('/checksums.txt')) {
          return {
            ok: true,
            status: 200,
            text: async () => `${'f'.repeat(64)}  ${asset}\n`,
            arrayBuffer: async () => new ArrayBuffer(0)
          }
        }
        return {
          ok: true,
          status: 200,
          text: async () => '',
          arrayBuffer: async () =>
            fakeBin.buffer.slice(fakeBin.byteOffset, fakeBin.byteOffset + fakeBin.byteLength)
        }
      }

      await assert.rejects(
        () =>
          installBerthBinary({
            version: '0.1.0',
            platform: 'linux',
            arch: 'x64',
            berthHomeOverride: tmpHome,
            fetchFn
          }),
        /SHA-256 verification failed/
      )

      await assert.rejects(() => stat(path.join(tmpHome, 'bin', 'berth')))
    } finally {
      await rm(tmpHome, { recursive: true, force: true })
    }
  })
})
