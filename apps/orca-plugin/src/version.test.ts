import { readFile } from 'node:fs/promises'
import * as path from 'node:path'
import { fileURLToPath } from 'node:url'
import { assert, describe, test } from 'orca/testing'
import { PLUGIN_VERSION } from './install'

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..', '..')

describe('manifest version sync', () => {
  test('orca-plugin.json, herdr-plugin.toml, vscode package.json, jetbrains gradle.properties, and installer constants stay aligned', async () => {
    const orcaRaw = await readFile(path.join(repoRoot, 'orca-plugin.json'), 'utf8')
    const orca = JSON.parse(orcaRaw) as { version?: string }

    const herdrRaw = await readFile(path.join(repoRoot, 'herdr-plugin.toml'), 'utf8')
    const herdrMatch = /^version\s*=\s*"([^"]+)"/m.exec(herdrRaw)

    const vscodePkgRaw = await readFile(path.join(repoRoot, 'apps', 'vscode-extension', 'package.json'), 'utf8')
    const vscodePkg = JSON.parse(vscodePkgRaw) as { version?: string }

    const vscodeInstallRaw = await readFile(path.join(repoRoot, 'apps', 'vscode-extension', 'src', 'install.ts'), 'utf8')
    const vscodeConstMatch = /export const EXTENSION_VERSION\s*=\s*'([^']+)'/.exec(vscodeInstallRaw)

    const gradlePropsRaw = await readFile(path.join(repoRoot, 'apps', 'jetbrains-plugin', 'gradle.properties'), 'utf8')
    const gradleVerMatch = /^pluginVersion\s*=\s*(\S+)/m.exec(gradlePropsRaw)

    const jbModelsRaw = await readFile(
      path.join(repoRoot, 'apps', 'jetbrains-plugin', 'src', 'main', 'kotlin', 'com', 'github', 'xrchitron', 'berth', 'BerthModels.kt'),
      'utf8'
    )
    const jbConstMatch = /const val PLUGIN_VERSION\s*=\s*"([^"]+)"/.exec(jbModelsRaw)

    assert.ok(orca.version, 'orca-plugin.json must define version')
    assert.ok(herdrMatch?.[1], 'herdr-plugin.toml must define version')
    assert.ok(vscodePkg.version, 'apps/vscode-extension/package.json must define version')
    assert.ok(vscodeConstMatch?.[1], 'apps/vscode-extension/src/install.ts must define EXTENSION_VERSION')
    assert.ok(gradleVerMatch?.[1], 'apps/jetbrains-plugin/gradle.properties must define pluginVersion')
    assert.ok(jbConstMatch?.[1], 'BerthModels.kt must define PLUGIN_VERSION')

    assert.equal(orca.version, '0.1.0')
    assert.equal(PLUGIN_VERSION, orca.version)
    assert.equal(herdrMatch[1], orca.version)
    assert.equal(vscodePkg.version, orca.version)
    assert.equal(vscodeConstMatch[1], orca.version)
    assert.equal(gradleVerMatch[1], orca.version)
    assert.equal(jbConstMatch[1], orca.version)
  })
})
