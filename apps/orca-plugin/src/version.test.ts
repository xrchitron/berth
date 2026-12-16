import { readFile } from 'node:fs/promises'
import * as path from 'node:path'
import { fileURLToPath } from 'node:url'
import { assert, describe, test } from 'orca/testing'
import { PLUGIN_VERSION } from './install'

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..', '..')

describe('manifest version sync', () => {
  test('orca-plugin.json, herdr-plugin.toml, and PLUGIN_VERSION stay aligned', async () => {
    const orcaRaw = await readFile(path.join(repoRoot, 'orca-plugin.json'), 'utf8')
    const orca = JSON.parse(orcaRaw) as { version?: string }

    const herdrRaw = await readFile(path.join(repoRoot, 'herdr-plugin.toml'), 'utf8')
    const herdrMatch = /^version\s*=\s*"([^"]+)"/m.exec(herdrRaw)

    assert.ok(orca.version, 'orca-plugin.json must define version')
    assert.ok(herdrMatch?.[1], 'herdr-plugin.toml must define version')
    assert.equal(orca.version, PLUGIN_VERSION)
    assert.equal(herdrMatch[1], orca.version)
  })
})
