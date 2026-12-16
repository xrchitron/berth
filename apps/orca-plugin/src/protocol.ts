import type { ActionResult, BerthViewState } from './status'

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
    'berth.resetStats': {
      output: ActionResult
    }
  }

  interface PluginPanelEvents {
    'berth.state': BerthViewState
  }
}
