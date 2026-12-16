package com.github.xrchitron.berth

import com.intellij.openapi.Disposable
import com.intellij.openapi.project.Project
import com.intellij.openapi.util.Disposer
import com.intellij.openapi.wm.StatusBar
import com.intellij.openapi.wm.StatusBarWidget
import com.intellij.openapi.wm.StatusBarWidgetFactory
import com.intellij.openapi.wm.ToolWindowManager
import com.intellij.util.Consumer
import java.awt.Component
import java.awt.event.MouseEvent

class BerthStatusBarWidgetFactory : StatusBarWidgetFactory {
    override fun getId(): String = BerthStatusBarWidget.WIDGET_ID

    override fun getDisplayName(): String = "Berth Queue & Memory"

    override fun isAvailable(project: Project): Boolean = true

    override fun createWidget(project: Project): StatusBarWidget = BerthStatusBarWidget(project)

    override fun disposeWidget(widget: StatusBarWidget) {
        Disposer.dispose(widget)
    }

    override fun canBeEnabledOn(statusBar: StatusBar): Boolean = true
}

class BerthStatusBarWidget(private val project: Project) :
    StatusBarWidget,
    StatusBarWidget.TextPresentation {

    companion object {
        const val WIDGET_ID = "BerthStatusBarWidget"
    }

    private var statusBar: StatusBar? = null
    private var subscription: Disposable? = null

    @Volatile
    private var snapshot: StatusBarSnapshot = BerthService.getInstance().getState().statusBar

    override fun ID(): String = WIDGET_ID

    override fun getPresentation(): StatusBarWidget.WidgetPresentation = this

    override fun install(statusBar: StatusBar) {
        this.statusBar = statusBar
        val service = BerthService.getInstance()
        snapshot = service.getState().statusBar
        subscription = service.addListener { state ->
            snapshot = state.statusBar
            statusBar.updateWidget(WIDGET_ID)
        }
        statusBar.updateWidget(WIDGET_ID)
    }

    override fun getText(): String = snapshot.text

    override fun getAlignment(): Float = Component.CENTER_ALIGNMENT

    override fun getTooltipText(): String = snapshot.tooltip

    override fun getClickConsumer(): Consumer<MouseEvent> = Consumer {
        val tw = ToolWindowManager.getInstance(project).getToolWindow("Berth") ?: return@Consumer
        if (tw.isVisible) {
            tw.hide(null)
        } else {
            tw.show(null)
        }
    }

    override fun dispose() {
        subscription?.let { Disposer.dispose(it) }
        subscription = null
        statusBar = null
    }
}
