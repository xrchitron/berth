// Minimal ambient declarations for Node built-ins used by the trusted-worker
// runtime, keeping the plugin strictly zero-dependency (no @types/node install).

declare const process: {
  readonly env: Record<string, string | undefined>
  readonly platform: string
  readonly arch: string
  readonly pid: number
  cwd(): string
  kill(pid: number, signal?: string | number): boolean
  on(event: 'exit', listener: () => void): void
}

interface Buffer extends Uint8Array {
  toString(encoding?: string): string
}

declare const Buffer: {
  concat(list: readonly Uint8Array[]): Buffer
  from(input: string, encoding?: string): Buffer
  from(input: ArrayBuffer | Uint8Array): Buffer
}

declare module 'node:child_process' {
  export interface ExecFileOptions {
    cwd?: string
    timeout?: number
    maxBuffer?: number
    env?: Record<string, string | undefined>
    encoding?: string
  }
  export interface ExecFileException extends Error {
    code?: number | string | null
    killed?: boolean
    signal?: string | null
  }
  export function execFile(
    file: string,
    args: readonly string[],
    options: ExecFileOptions,
    callback: (error: ExecFileException | null, stdout: string, stderr: string) => void
  ): {
    stdin?: { write(data: string): void; end(): void } | null
    kill(signal?: string): boolean
  }
}

declare module 'node:crypto' {
  export interface Hash {
    update(data: Uint8Array | string): Hash
    digest(encoding: 'hex'): string
    digest(): Buffer
  }
  export function createHash(algorithm: string): Hash
  export function randomBytes(size: number): Buffer
  export function timingSafeEqual(a: Uint8Array, b: Uint8Array): boolean
}

declare module 'node:fs' {
  export const constants: {
    readonly F_OK: number
    readonly R_OK: number
    readonly W_OK: number
    readonly X_OK: number
  }
  export function accessSync(path: string, mode?: number): void
  export function rmSync(path: string, options?: { recursive?: boolean; force?: boolean }): void
}

declare module 'node:fs/promises' {
  export function access(path: string, mode?: number): Promise<void>
  export function chmod(path: string, mode: number): Promise<void>
  export function mkdir(path: string, options?: { recursive?: boolean }): Promise<string | undefined>
  export function mkdtemp(prefix: string): Promise<string>
  export function readFile(path: string, encoding: 'utf8'): Promise<string>
  export function readFile(path: string): Promise<Buffer>
  export function rename(oldPath: string, newPath: string): Promise<void>
  export function rm(path: string, options?: { recursive?: boolean; force?: boolean }): Promise<void>
  export function stat(path: string): Promise<{ mode: number; size: number }>
  export function unlink(path: string): Promise<void>
  export function writeFile(path: string, data: Uint8Array | string, options?: { mode?: number }): Promise<void>
}

declare module 'node:os' {
  export function homedir(): string
  export function tmpdir(): string
}

declare module 'node:path' {
  export const delimiter: string
  export const sep: string
  export function dirname(p: string): string
  export function join(...paths: string[]): string
  export function resolve(...paths: string[]): string
}
