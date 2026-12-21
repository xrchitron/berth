import { createHash, randomBytes, timingSafeEqual } from 'node:crypto'
import { chmod, mkdir, rename, unlink, writeFile } from 'node:fs/promises'
import * as http from 'node:http'
import * as https from 'node:https'
import * as os from 'node:os'
import * as path from 'node:path'

export const EXTENSION_VERSION = '0.1.4'
export const DEFAULT_RELEASE_BASE_URL = 'https://github.com/xrchitron/berth/releases/download'
const MAX_REDIRECTS = 5
const DOWNLOAD_TIMEOUT_MS = 30000

export type SupportedPlatform = 'darwin' | 'linux'
export type SupportedArch = 'arm64' | 'amd64'

export interface PlatformTarget {
  os: SupportedPlatform
  arch: SupportedArch
}

export interface FetchResponseLike {
  ok: boolean
  status: number
  statusText?: string
  text(): Promise<string>
  arrayBuffer(): Promise<ArrayBuffer>
}

export type FetchLike = (url: string) => Promise<FetchResponseLike>

export interface InstallOptions {
  version?: string
  baseUrl?: string
  platform?: string
  arch?: string
  env?: Record<string, string | undefined>
  homedir?: string
  berthHomeOverride?: string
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
  homedir: string = os.homedir(),
  explicitOverride?: string
): string {
  const settingOverride = explicitOverride?.trim()
  if (settingOverride) return settingOverride
  const envOverride = env.BERTH_HOME?.trim()
  if (envOverride) return envOverride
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

function downloadBuffer(url: string, redirectsLeft = MAX_REDIRECTS): Promise<{ status: number; body: Buffer }> {
  return new Promise((resolve, reject) => {
    const parsed = new URL(url)
    const client = parsed.protocol === 'http:' ? http : https
    const req = client.get(
      parsed,
      {
        headers: {
          'User-Agent': `berth-vscode-extension/${EXTENSION_VERSION}`
        },
        timeout: DOWNLOAD_TIMEOUT_MS
      },
      (res) => {
        const status = res.statusCode ?? 0
        const location = res.headers.location
        if (status >= 300 && status < 400 && location) {
          res.resume()
          if (redirectsLeft <= 0) {
            reject(new Error(`Too many redirects while fetching ${url}`))
            return
          }
          const nextUrl = new URL(location, parsed).toString()
          void downloadBuffer(nextUrl, redirectsLeft - 1).then(resolve, reject)
          return
        }

        const chunks: Buffer[] = []
        res.on('data', (chunk: Buffer | string) => {
          chunks.push(typeof chunk === 'string' ? Buffer.from(chunk) : chunk)
        })
        res.on('end', () => {
          resolve({ status, body: Buffer.concat(chunks) })
        })
        res.on('error', reject)
      }
    )

    req.on('timeout', () => {
      req.destroy(new Error(`Request timed out after ${DOWNLOAD_TIMEOUT_MS}ms for ${url}`))
    })
    req.on('error', reject)
  })
}

export function defaultNodeFetch(url: string): Promise<FetchResponseLike> {
  return downloadBuffer(url).then(({ status, body }) => ({
    ok: status >= 200 && status < 300,
    status,
    text: async () => body.toString('utf8'),
    arrayBuffer: async () => Uint8Array.from(body).buffer
  }))
}

export async function installBerthBinary(options: InstallOptions = {}): Promise<InstallResult> {
  const version = (options.version ?? EXTENSION_VERSION).replace(/^v/, '')
  const baseUrl = (options.baseUrl ?? DEFAULT_RELEASE_BASE_URL).replace(/\/+$/, '')
  const platform = options.platform ?? process.platform
  const arch = options.arch ?? process.arch
  const target = resolvePlatformTarget(platform, arch)
  if (!target) {
    throw new Error(`Unsupported platform ${platform}/${arch}; Berth supports macOS and Linux.`)
  }

  const fetchFn: FetchLike = options.fetchFn ?? defaultNodeFetch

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

  const berthHome = resolveBerthHome(options.env, platform, options.homedir, options.berthHomeOverride)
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
