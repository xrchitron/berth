import type { ActionResult, BerthViewState } from './status'

export type PanelTabId = 'live' | 'weights' | 'telemetry' | 'setup'

export type { ActionResult, BerthViewState }

declare module 'orca' {
  interface PluginRequests {
    'berth.view.get': {
      output: BerthViewState
    }
    'berth.refresh': {
      input: { includeDoctor?: boolean } | undefined
      output: BerthViewState
    }
    'berth.installBinary': {
      output: ActionResult
    }
    'berth.setupHooks': {
      input: { agents?: string[] } | undefined
      output: ActionResult
    }
    'berth.removeHooks': {
      input: { agents?: string[] } | undefined
      output: ActionResult
    }
    'berth.releaseLease': {
      input: { label: string; shadow?: boolean }
      output: ActionResult
    }
    'berth.bumpWaiter': {
      input: { id: number }
      output: ActionResult
    }
    'berth.forceWaiter': {
      input: { id: number }
      output: ActionResult
    }
    'berth.resetStats': {
      output: ActionResult
    }
    'berth.selectTab': {
      input: { tab: PanelTabId }
      output: { ok: boolean; tab: PanelTabId }
    }
  }

  interface PluginPanelEvents {
    'berth.state': BerthViewState
    'berth.tab': { tab: PanelTabId }
  }
}
