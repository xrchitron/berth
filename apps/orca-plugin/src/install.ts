import { createHash, randomBytes, timingSafeEqual } from 'node:crypto'
import { chmod, mkdir, rename, unlink, writeFile } from 'node:fs/promises'
import * as os from 'node:os'
import * as path from 'node:path'

export const PLUGIN_VERSION = '0.1.7'
export const DEFAULT_RELEASE_BASE_URL = 'https://github.com/xrchitron/berth/releases/download'

export type SupportedPlatform = 'darwin' | 'linux'
export type SupportedArch = 'arm64' | 'amd64'

export interface PlatformTarget {
  os: SupportedPlatform
  arch: SupportedArch
}

export type FetchLike = (url: string) => Promise<{
  ok: boolean
  status: number
  statusText?: string
  text(): Promise<string>
  arrayBuffer(): Promise<ArrayBuffer>
}>

export interface InstallOptions {
  version?: string
  baseUrl?: string
  platform?: string
  arch?: string
  env?: Record<string, string | undefined>
  homedir?: string
  fetchFn?: FetchLike
}

export interface InstallResult {
  binaryPath: string
  version: string
  sha256: string
  assetName: string
}

export function resolveBerthHome(
  env: Record<string, string | undefined> = process.env,
  platform: string = process.platform,
  homedir: string = os.homedir()
): string {
  const override = env.BERTH_HOME?.trim()
  if (override) return override
  if (platform === 'darwin') {
    return path.join(homedir, 'Library', 'Application Support', 'berth')
  }
  const xdg = env.XDG_DATA_HOME?.trim()
  if (xdg) {
    return path.join(xdg, 'berth')
  }
  return path.join(homedir, '.local', 'share', 'berth')
}

export function resolvePlatformTarget(
  platform: string = process.platform,
  arch: string = process.arch
): PlatformTarget | null {
  if (platform !== 'darwin' && platform !== 'linux') {
    return null
  }
  const mappedArch: SupportedArch | null =
    arch === 'arm64' ? 'arm64' : arch === 'x64' || arch === 'amd64' ? 'amd64' : null
  if (!mappedArch) return null
  return { os: platform, arch: mappedArch }
}

export function binaryAssetName(version: string, target: PlatformTarget): string {
  const clean = version.replace(/^v/, '')
  return `berth_${clean}_${target.os}_${target.arch}`
}

export function parseChecksums(text: string): Map<string, string> {
  const map = new Map<string, string>()
  for (const rawLine of text.split(/\r?\n/)) {
    const line = rawLine.trim()
    if (!line) continue
    const match = /^([a-fA-F0-9]{64})\s+\*?(.+)$/.exec(line)
    if (!match) continue
    const hex = match[1].toLowerCase()
    const name = match[2].trim()
    map.set(name, hex)
  }
  return map
}

export function computeSha256Hex(bytes: Uint8Array): string {
  return createHash('sha256').update(bytes).digest('hex')
}

export function verifySha256(bytes: Uint8Array, expectedHex: string): boolean {
  const normalized = expectedHex.trim().toLowerCase()
  if (!/^[a-f0-9]{64}$/.test(normalized)) {
    return false
  }
  const actual = computeSha256Hex(bytes)
  const a = Buffer.from(actual, 'hex')
  const b = Buffer.from(normalized, 'hex')
  if (a.length !== b.length) return false
  return timingSafeEqual(a, b)
}

export async function installBerthBinary(options: InstallOptions = {}): Promise<InstallResult> {
  const version = (options.version ?? PLUGIN_VERSION).replace(/^v/, '')
  const baseUrl = (options.baseUrl ?? DEFAULT_RELEASE_BASE_URL).replace(/\/+$/, '')
  const platform = options.platform ?? process.platform
  const arch = options.arch ?? process.arch
  const target = resolvePlatformTarget(platform, arch)
  if (!target) {
    throw new Error(`Unsupported platform ${platform}/${arch}; Berth supports macOS and Linux.`)
  }

  const fetchFn: FetchLike = options.fetchFn ?? (globalThis.fetch as unknown as FetchLike)
  if (typeof fetchFn !== 'function') {
    throw new Error('Global fetch is unavailable in this runtime.')
  }

  const releaseUrl = `${baseUrl}/v${version}`
  const assetName = binaryAssetName(version, target)
  const checksumsUrl = `${releaseUrl}/checksums.txt`
  const binaryUrl = `${releaseUrl}/${assetName}`

  const checksumsResp = await fetchFn(checksumsUrl)
  if (!checksumsResp.ok) {
    throw new Error(`Failed to fetch checksums.txt (HTTP ${checksumsResp.status}).`)
  }
  const checksums = parseChecksums(await checksumsResp.text())
  const expectedSha = checksums.get(assetName)
  if (!expectedSha) {
    throw new Error(`checksums.txt does not contain an entry for ${assetName}.`)
  }

  const binaryResp = await fetchFn(binaryUrl)
  if (!binaryResp.ok) {
    throw new Error(`Failed to download ${assetName} (HTTP ${binaryResp.status}).`)
  }
  const bytes = new Uint8Array(await binaryResp.arrayBuffer())
  if (bytes.byteLength === 0) {
    throw new Error(`Downloaded binary ${assetName} is empty.`)
  }

  if (!verifySha256(bytes, expectedSha)) {
    throw new Error(`SHA-256 verification failed for ${assetName}; installation aborted.`)
  }

  const berthHome = resolveBerthHome(options.env, platform, options.homedir)
  const binDir = path.join(berthHome, 'bin')
  await mkdir(binDir, { recursive: true })

  const finalPath = path.join(binDir, 'berth')
  const tmpName = `.berth.tmp.${process.pid}.${randomBytes(6).toString('hex')}`
  const tmpPath = path.join(binDir, tmpName)

  try {
    await writeFile(tmpPath, bytes, { mode: 0o755 })
    await chmod(tmpPath, 0o755)
    await rename(tmpPath, finalPath)
  } catch (err) {
    await unlink(tmpPath).catch(() => {})
    throw err
  }

  return {
    binaryPath: finalPath,
    version,
    sha256: expectedSha,
    assetName
  }
}
