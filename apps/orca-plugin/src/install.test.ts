import { access, mkdtemp, readFile, rm, stat } from 'node:fs/promises'
import * as os from 'node:os'
import * as path from 'node:path'
import { afterEach, assert, describe, test } from 'orca/testing'
import {
  binaryAssetName,
  computeSha256Hex,
  installBerthBinary,
  parseChecksums,
  resolveBerthHome,
  resolvePlatformTarget,
  verifySha256,
  type FetchLike
} from './install'

const tempDirs: string[] = []

afterEach(async () => {
  while (tempDirs.length > 0) {
    const dir = tempDirs.pop()
    if (dir) {
      await rm(dir, { recursive: true, force: true })
    }
  }
})

function mockFetch(routes: Record<string, { status: number; body: Uint8Array | string }>): FetchLike {
  return async (url: string) => {
    const entry = routes[url]
    if (!entry) {
      return {
        ok: false,
        status: 404,
        text: async () => 'Not Found',
        arrayBuffer: async () => new ArrayBuffer(0)
      }
    }
    const bytes = typeof entry.body === 'string' ? Buffer.from(entry.body, 'utf8') : entry.body
    return {
      ok: entry.status >= 200 && entry.status < 300,
      status: entry.status,
      text: async () => Buffer.from(bytes).toString('utf8'),
      arrayBuffer: async () => {
        const copy = new Uint8Array(bytes.byteLength)
        copy.set(bytes)
        return copy.buffer
      }
    }
  }
}

describe('install helpers', () => {
  test('resolves BERTH_HOME override, macOS Application Support, and Linux XDG defaults', () => {
    assert.equal(resolveBerthHome({ BERTH_HOME: '/tmp/custom-berth' }, 'darwin', '/Users/dev'), '/tmp/custom-berth')
    assert.equal(
      resolveBerthHome({}, 'darwin', '/Users/dev'),
      path.join('/Users/dev', 'Library', 'Application Support', 'berth')
    )
    assert.equal(
      resolveBerthHome({ XDG_DATA_HOME: '/home/dev/.data' }, 'linux', '/home/dev'),
      path.join('/home/dev/.data', 'berth')
    )
    assert.equal(
      resolveBerthHome({}, 'linux', '/home/dev'),
      path.join('/home/dev', '.local', 'share', 'berth')
    )
  })

  test('maps darwin and linux architectures and rejects unsupported platforms', () => {
    assert.deepEqual(resolvePlatformTarget('darwin', 'arm64'), { os: 'darwin', arch: 'arm64' })
    assert.deepEqual(resolvePlatformTarget('linux', 'x64'), { os: 'linux', arch: 'amd64' })
    assert.equal(resolvePlatformTarget('win32', 'x64'), null)
  })

  test('parses SHA-256 checksums and verifies digest', () => {
    const payload = Buffer.from('#!/bin/sh\necho berth\n', 'utf8')
    const digest = computeSha256Hex(payload)
    const map = parseChecksums(`${digest}  berth_0.1.0_darwin_arm64\n`)
    assert.equal(map.get('berth_0.1.0_darwin_arm64'), digest)
    assert.equal(verifySha256(payload, digest), true)
    assert.equal(verifySha256(payload, '0'.repeat(64)), false)
  })
})

describe('installBerthBinary', () => {
  test('downloads binary, verifies SHA-256, and writes atomically with 0755 permissions', async () => {
    const dir = await mkdtemp(path.join(os.tmpdir(), 'berth-install-ok-'))
    tempDirs.push(dir)

    const payload = Buffer.from('#!/bin/sh\necho "berth 0.1.0"\n', 'utf8')
    const sha = computeSha256Hex(payload)
    const asset = binaryAssetName('0.1.0', { os: 'darwin', arch: 'arm64' })
    const baseUrl = 'https://example.test/releases/download'

    const result = await installBerthBinary({
      version: '0.1.0',
      baseUrl,
      platform: 'darwin',
      arch: 'arm64',
      env: { BERTH_HOME: dir },
      fetchFn: mockFetch({
        [`${baseUrl}/v0.1.0/checksums.txt`]: { status: 200, body: `${sha}  ${asset}\n` },
        [`${baseUrl}/v0.1.0/${asset}`]: { status: 200, body: payload }
      })
    })

    const expectedPath = path.join(dir, 'bin', 'berth')
    assert.equal(result.binaryPath, expectedPath)
    assert.equal(result.sha256, sha)
    assert.equal(await readFile(expectedPath, 'utf8'), payload.toString('utf8'))
    const info = await stat(expectedPath)
    assert.equal(info.mode & 0o777, 0o755)
  })

  test('rejects tampered binary and leaves destination absent', async () => {
    const dir = await mkdtemp(path.join(os.tmpdir(), 'berth-install-tamper-'))
    tempDirs.push(dir)

    const goodPayload = Buffer.from('good-binary', 'utf8')
    const tamperedPayload = Buffer.from('tampered-binary', 'utf8')
    const sha = computeSha256Hex(goodPayload)
    const asset = binaryAssetName('0.1.0', { os: 'linux', arch: 'amd64' })
    const baseUrl = 'https://example.test/releases/download'

    await assert.rejects(
      () =>
        installBerthBinary({
          version: '0.1.0',
          baseUrl,
          platform: 'linux',
          arch: 'x64',
          env: { BERTH_HOME: dir },
          fetchFn: mockFetch({
            [`${baseUrl}/v0.1.0/checksums.txt`]: { status: 200, body: `${sha}  ${asset}\n` },
            [`${baseUrl}/v0.1.0/${asset}`]: { status: 200, body: tamperedPayload }
          })
        }),
      /SHA-256 verification failed/
    )

    await assert.rejects(() => access(path.join(dir, 'bin', 'berth')))
  })

  test('fails clearly on unsupported operating system before making any network calls', async () => {
    let called = false
    await assert.rejects(
      () =>
        installBerthBinary({
          platform: 'win32',
          arch: 'x64',
          fetchFn: async () => {
            called = true
            throw new Error('should not fetch')
          }
        }),
      /Unsupported platform/
    )
    assert.equal(called, false)
  })
})
