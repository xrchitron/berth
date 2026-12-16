package com.github.xrchitron.berth

import com.intellij.openapi.options.Configurable
import com.intellij.ui.components.JBLabel
import com.intellij.ui.components.JBTextField
import com.intellij.util.ui.FormBuilder
import java.awt.BorderLayout
import javax.swing.JComponent
import javax.swing.JPanel
import javax.swing.JSpinner
import javax.swing.SpinnerNumberModel

class BerthConfigurable : Configurable {
    private var binaryPathField: JBTextField? = null
    private var berthHomeField: JBTextField? = null
    private var pollIntervalSpinner: JSpinner? = null

    override fun getDisplayName(): String = "Berth"

    override fun createComponent(): JComponent {
        val binField = JBTextField()
        binField.emptyText.text = "Auto-discover (BERTH_HOME/bin/berth, PATH, ~/.local/bin/berth)"
        binaryPathField = binField

        val homeField = JBTextField()
        homeField.emptyText.text = "Platform default (~/Library/Application Support/berth or ~/.local/share/berth)"
        berthHomeField = homeField

        val spinner = JSpinner(
            SpinnerNumberModel(
                BerthSettingsState.DEFAULT_POLL_INTERVAL_MS,
                BerthSettingsState.MIN_POLL_INTERVAL_MS,
                BerthSettingsState.MAX_POLL_INTERVAL_MS,
                500
            )
        )
        pollIntervalSpinner = spinner

        reset()

        val form = FormBuilder.createFormBuilder()
            .addLabeledComponent(JBLabel("Berth binary path:"), binField, 1, false)
            .addLabeledComponent(JBLabel("BERTH_HOME directory:"), homeField, 1, false)
            .addLabeledComponent(JBLabel("Poll interval (ms):"), spinner, 1, false)
            .addComponentFillVertically(JPanel(), 0)
            .panel

        val root = JPanel(BorderLayout())
        root.add(form, BorderLayout.NORTH)
        return root
    }

    override fun isModified(): Boolean {
        val settings = BerthSettingsState.getInstance()
        val bin = binaryPathField?.text?.trim().orEmpty()
        val home = berthHomeField?.text?.trim().orEmpty()
        val poll = (pollIntervalSpinner?.value as? Number)?.toInt() ?: settings.pollIntervalMs
        return bin != settings.binaryPath || home != settings.berthHome || poll != settings.pollIntervalMs
    }

    override fun apply() {
        val settings = BerthSettingsState.getInstance()
        settings.binaryPath = binaryPathField?.text?.trim().orEmpty()
        settings.berthHome = berthHomeField?.text?.trim().orEmpty()
        val poll = (pollIntervalSpinner?.value as? Number)?.toInt()
            ?: BerthSettingsState.DEFAULT_POLL_INTERVAL_MS
        settings.pollIntervalMs = poll
        BerthService.getInstance().onSettingsChanged()
    }

    override fun reset() {
        val settings = BerthSettingsState.getInstance()
        binaryPathField?.text = settings.binaryPath
        berthHomeField?.text = settings.berthHome
        pollIntervalSpinner?.value = settings.pollIntervalMs
    }

    override fun disposeUIResources() {
        binaryPathField = null
        berthHomeField = null
        pollIntervalSpinner = null
    }
}
