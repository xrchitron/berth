package com.github.xrchitron.berth

import com.intellij.openapi.actionSystem.ActionUpdateThread
import com.intellij.openapi.actionSystem.AnActionEvent
import com.intellij.openapi.application.ApplicationManager
import com.intellij.openapi.ide.CopyPasteManager
import com.intellij.openapi.project.DumbAwareAction
import com.intellij.openapi.project.Project
import com.intellij.openapi.wm.ToolWindowManager
import com.intellij.util.concurrency.AppExecutorUtil
import org.jetbrains.plugins.terminal.TerminalToolWindowManager
import java.awt.datatransfer.StringSelection

object BerthTerminalLauncher {
    private fun shellQuote(arg: String): String = "'" + arg.replace("'", "'\\''") + "'"

    fun openBerthTop(project: Project) {
        val service = BerthService.getInstance()
        AppExecutorUtil.getAppExecutorService().execute {
            val (binaryPath, berthHome) = service.currentBinaryAndHome()
            ApplicationManager.getApplication().invokeLater {
                if (project.isDisposed) return@invokeLater
                if (binaryPath.isNullOrBlank()) {
                    service.notifyBalloon(
                        project,
                        "Berth binary is not installed. Run Tools -> Berth -> Install / Update Berth Binary first.",
                        ok = false
                    )
                    return@invokeLater
                }

                val command = if (berthHome.isNotBlank()) {
                    "BERTH_HOME=${shellQuote(berthHome)} ${shellQuote(binaryPath)} top"
                } else {
                    "${shellQuote(binaryPath)} top"
                }

                val launched = runCatching {
                    OptionalTerminalBridge.open(project, command)
                }.getOrDefault(false)

                if (!launched) {
                    runCatching {
                        CopyPasteManager.getInstance().setContents(StringSelection(command))
                    }
                    service.notifyBalloon(
                        project,
                        "Terminal plugin unavailable. Copied command to clipboard: $command",
                        ok = true
                    )
                }
            }
        }
    }
}

private object OptionalTerminalBridge {
    @Suppress("DEPRECATION")
    fun open(project: Project, command: String): Boolean {
        val manager = TerminalToolWindowManager.getInstance(project)
        val workingDir = project.basePath ?: System.getProperty("user.home", ".")
        val widget = manager.createLocalShellWidget(workingDir, "Berth TUI")
        widget.executeCommand(command)
        return true
    }
}

class OpenDashboardAction : DumbAwareAction() {
    override fun getActionUpdateThread(): ActionUpdateThread = ActionUpdateThread.BGT

    override fun actionPerformed(e: AnActionEvent) {
        val project = e.project ?: return
        ToolWindowManager.getInstance(project).getToolWindow("Berth")?.show(null)
        BerthService.getInstance().refreshAsync(forceDoctor = true)
    }
}

class OpenTuiAction : DumbAwareAction() {
    override fun getActionUpdateThread(): ActionUpdateThread = ActionUpdateThread.BGT

    override fun actionPerformed(e: AnActionEvent) {
        val project = e.project ?: return
        BerthTerminalLauncher.openBerthTop(project)
    }
}

class RefreshStatusAction : DumbAwareAction() {
    override fun getActionUpdateThread(): ActionUpdateThread = ActionUpdateThread.BGT

    override fun actionPerformed(e: AnActionEvent) {
        BerthService.getInstance().refreshAsync(forceDoctor = true)
    }
}

class SetupHooksAction : DumbAwareAction() {
    override fun getActionUpdateThread(): ActionUpdateThread = ActionUpdateThread.BGT

    override fun actionPerformed(e: AnActionEvent) {
        BerthService.getInstance().setupHooksAsync(e.project, remove = false)
    }
}

class RemoveHooksAction : DumbAwareAction() {
    override fun getActionUpdateThread(): ActionUpdateThread = ActionUpdateThread.BGT

    override fun actionPerformed(e: AnActionEvent) {
        BerthService.getInstance().setupHooksAsync(e.project, remove = true)
    }
}

class InstallBinaryAction : DumbAwareAction() {
    override fun getActionUpdateThread(): ActionUpdateThread = ActionUpdateThread.BGT

    override fun actionPerformed(e: AnActionEvent) {
        BerthService.getInstance().installBinaryAsync(e.project)
    }
}
