import * as vscode from 'vscode'
import {
  BerthController,
  DEFAULT_POLL_INTERVAL_MS,
  type QuickPickItemLike,
  type VsCodeHostAdapter
} from './controller'
import type { BerthConfig, HostToWebviewMessage, StatusBarSnapshot, WebviewToHostMessage } from './types'
import { buildWebviewDocument, createNonce } from './webviewHtml'

const SIDEBAR_VIEW_ID = 'berth.sidebarView'
const TUI_TERMINAL_NAME = 'Berth TUI'

class BerthSidebarViewProvider implements vscode.WebviewViewProvider {
  private view: vscode.WebviewView | null = null
  private controller: BerthController | null = null

  public attachController(controller: BerthController): void {
    this.controller = controller
  }

  public resolveWebviewView(webviewView: vscode.WebviewView): void {
    this.view = webviewView
    webviewView.webview.options = {
      enableScripts: true
    }

    const nonce = createNonce()
    const initialBody = this.controller?.getCurrentBodyHtml() ?? ''
    webviewView.webview.html = buildWebviewDocument(nonce, initialBody)

    const msgSub = webviewView.webview.onDidReceiveMessage((raw: unknown) => {
      if (!this.controller || !raw || typeof raw !== 'object') return
      void this.controller.handleWebviewMessage(raw as WebviewToHostMessage)
    })

    webviewView.onDidDispose(() => {
      msgSub.dispose()
      if (this.view === webviewView) {
        this.view = null
      }
    })
  }

  public postMessage(message: HostToWebviewMessage): void {
    if (!this.view) return
    void this.view.webview.postMessage(message)
  }
}

let activeController: BerthController | null = null

export function activate(context: vscode.ExtensionContext): void {
  const statusBarItem = vscode.window.createStatusBarItem(vscode.StatusBarAlignment.Right, 100)
  statusBarItem.command = 'berth.openDashboard'
  statusBarItem.text = '$(pulse) Berth'
  statusBarItem.tooltip = 'Berth: starting'
  statusBarItem.show()

  const sidebarProvider = new BerthSidebarViewProvider()

  const host: VsCodeHostAdapter = {
    getConfig(): BerthConfig {
      const cfg = vscode.workspace.getConfiguration('berth')
      return {
        binaryPath: cfg.get<string>('binaryPath', ''),
        berthHome: cfg.get<string>('berthHome', ''),
        pollIntervalMs: cfg.get<number>('pollIntervalMs', DEFAULT_POLL_INTERVAL_MS)
      }
    },
    updateStatusBar(snapshot: StatusBarSnapshot): void {
      statusBarItem.text = snapshot.text
      statusBarItem.tooltip = snapshot.tooltip
      if (snapshot.severity === 'error') {
        statusBarItem.backgroundColor = new vscode.ThemeColor('statusBarItem.errorBackground')
      } else if (snapshot.severity === 'warning') {
        statusBarItem.backgroundColor = new vscode.ThemeColor('statusBarItem.warningBackground')
      } else {
        statusBarItem.backgroundColor = undefined
      }
    },
    postWebviewMessage(message: HostToWebviewMessage): void {
      sidebarProvider.postMessage(message)
    },
    async focusSidebar(): Promise<void> {
      await vscode.commands.executeCommand('berth.sidebarView.focus')
    },
    openTuiTerminal(binaryPath: string, berthHome: string, env?: Record<string, string | undefined>): void {
      const existing = vscode.window.terminals.find((t) => t.name === TUI_TERMINAL_NAME)
      if (existing) {
        existing.show()
        return
      }
      const termEnv: Record<string, string | null | undefined> = {}
      if (berthHome) {
        termEnv.BERTH_HOME = berthHome
      }
      if (env?.PATH) {
        termEnv.PATH = env.PATH
      }
      const terminal = vscode.window.createTerminal({
        name: TUI_TERMINAL_NAME,
        shellPath: binaryPath,
        shellArgs: ['top'],
        env: Object.keys(termEnv).length > 0 ? termEnv : undefined
      })
      terminal.show()
    },
    showInfo(message: string): void {
      void vscode.window.showInformationMessage(message)
    },
    showWarning(message: string): void {
      void vscode.window.showWarningMessage(message)
    },
    showError(message: string): void {
      void vscode.window.showErrorMessage(message)
    },
    async confirmModal(message: string, confirmLabel: string): Promise<boolean> {
      const picked = await vscode.window.showWarningMessage(message, { modal: true }, confirmLabel)
      return picked === confirmLabel
    },
    async pickLease(items: readonly QuickPickItemLike[]): Promise<QuickPickItemLike | undefined> {
      const picked = await vscode.window.showQuickPick(
        items.map((item) => ({
          label: item.label,
          description: item.description,
          detail: item.detail,
          shadow: item.shadow
        })),
        {
          title: 'Release Berth Stack Lease',
          placeHolder: 'Select an active stack lease to release'
        }
      )
      return picked
    },
    async pickWaiter(
      items: readonly QuickPickItemLike[],
      title: string,
      placeHolder: string
    ): Promise<QuickPickItemLike | undefined> {
      const picked = await vscode.window.showQuickPick(
        items.map((item) => ({
          label: item.label,
          description: item.description,
          detail: item.detail,
          waiterId: item.waiterId
        })),
        { title, placeHolder }
      )
      return picked
    }
  }

  const controller = new BerthController(host)
  sidebarProvider.attachController(controller)
  activeController = controller

  context.subscriptions.push(
    statusBarItem,
    { dispose: () => controller.dispose() },
    vscode.window.registerWebviewViewProvider(SIDEBAR_VIEW_ID, sidebarProvider, {
      webviewOptions: { retainContextWhenHidden: true }
    }),
    vscode.commands.registerCommand('berth.openDashboard', () => controller.openDashboard()),
    vscode.commands.registerCommand('berth.openTui', () => controller.openTui()),
    vscode.commands.registerCommand('berth.refresh', () => controller.refresh(true)),
    vscode.commands.registerCommand('berth.releaseLease', () => controller.releaseLeaseInteractive()),
    vscode.commands.registerCommand('berth.bumpWaiter', () => controller.bumpWaiterInteractive()),
    vscode.commands.registerCommand('berth.forceWaiter', () => controller.forceWaiterInteractive()),
    vscode.commands.registerCommand('berth.installBinary', () => controller.installBinary()),
    vscode.commands.registerCommand('berth.setupHooks', () => controller.setupHooks()),
    vscode.commands.registerCommand('berth.removeHooks', () => controller.removeHooks()),
    vscode.commands.registerCommand('berth.resetStats', () => controller.resetStatsWithConfirm()),
    vscode.workspace.onDidChangeConfiguration((event) => {
      if (event.affectsConfiguration('berth')) {
        controller.onConfigChanged()
      }
    }),
    vscode.window.onDidChangeWindowState((state) => {
      controller.onWindowFocusChanged(state.focused)
    })
  )

  controller.start()
}

export function deactivate(): void {
  activeController?.dispose()
  activeController = null
}
