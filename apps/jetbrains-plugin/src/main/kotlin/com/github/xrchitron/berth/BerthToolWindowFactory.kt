package com.github.xrchitron.berth

import com.intellij.openapi.Disposable
import com.intellij.openapi.project.DumbAware
import com.intellij.openapi.project.Project
import com.intellij.openapi.ui.Messages
import com.intellij.openapi.util.Disposer
import com.intellij.openapi.wm.ToolWindow
import com.intellij.openapi.wm.ToolWindowFactory
import com.intellij.ui.JBColor
import com.intellij.ui.components.JBLabel
import com.intellij.ui.components.JBPanel
import com.intellij.ui.components.JBScrollPane
import com.intellij.ui.components.JBTabbedPane
import com.intellij.ui.content.ContentFactory
import com.intellij.ui.table.JBTable
import com.intellij.util.ui.JBUI
import java.awt.BorderLayout
import java.awt.FlowLayout
import java.awt.Font
import java.awt.GridLayout
import java.util.Locale
import javax.swing.Box
import javax.swing.BoxLayout
import javax.swing.JButton
import javax.swing.JPanel
import javax.swing.JProgressBar
import javax.swing.ListSelectionModel
import javax.swing.table.DefaultTableModel
import javax.swing.table.TableRowSorter

class BerthToolWindowFactory : ToolWindowFactory, DumbAware {
    override fun createToolWindowContent(project: Project, toolWindow: ToolWindow) {
        val panel = BerthToolWindowPanel(project)
        val content = ContentFactory.getInstance().createContent(panel, "", false)
        Disposer.register(content, panel)
        toolWindow.contentManager.addContent(content)
    }
}

class BerthToolWindowPanel(private val project: Project) : JBPanel<BerthToolWindowPanel>(BorderLayout()), Disposable {
    private val service = BerthService.getInstance()
    private val subscription: Disposable

    // Header
    private val pressureLabel = JBLabel("Pressure: unknown")
    private val refreshButton = JButton("Refresh")
    private val openTuiHeaderButton = JButton("Open TUI")

    // Tab 1: Queue & Leases
    private val policyLabel = JBLabel("Policy: learned")
    private val budgetLabel = JBLabel("Shared Budget: —")
    private val budgetBar = JProgressBar(0, 100)
    private val ramLabel = JBLabel("Host Memory: —")
    private val ramBar = JProgressBar(0, 100)
    private val cpuLabel = JBLabel("CPU Load: —")
    private val cpuBar = JProgressBar(0, 100)
    private val swapLabel = JBLabel("")
    private val daemonNoticeLabel = JBLabel("")

    private val runningModel = readOnlyTableModel("Label", "Memory", "Source", "Elapsed")
    private val runningTable = JBTable(runningModel)

    private val leasesModel = readOnlyTableModel("Label", "Weight", "Status", "Held / Expires")
    private val leasesTable = JBTable(leasesModel)
    private val releaseLeaseButton = JButton("Release Selected Lease")
    private var currentLeases: List<LeaseView> = emptyList()

    private val waitingModel = readOnlyTableModel("#", "Label", "Priority", "Est", "Reason")
    private val waitingTable = JBTable(waitingModel)
    private val bumpWaiterButton = JButton("Bump")
    private val forceWaiterButton = JButton("Force Run")
    private var currentWaiters: List<WaiterSnapshot> = emptyList()
    private var currentStatus: StatusResponse? = null

    // Tab 2: Learned P90
    private val learnedSummaryLabel = JBLabel("Measured from process-tree physical peaks.")
    private val resetStatsButton = JButton("Reset Samples")
    private val learnedModel = object : DefaultTableModel(
        arrayOf("Repo · Command", "Samples", "Estimate", "Last Peak", "Source"),
        0
    ) {
        override fun isCellEditable(row: Int, column: Int): Boolean = false
        override fun getColumnClass(columnIndex: Int): Class<*> =
            if (columnIndex == 1) java.lang.Integer::class.java else java.lang.String::class.java
    }
    private val learnedTable = JBTable(learnedModel)

    // Tab 3: Telemetry & Shadow
    private val telemetryModeLabel = JBLabel("Live scheduling accuracy and pressure excursion metrics.")
    private val telemetryKvModel = readOnlyTableModel("Metric", "Value")
    private val telemetryKvTable = JBTable(telemetryKvModel)
    private val recentRunsModel = readOnlyTableModel("Label", "Predicted", "Peak", "Outcome", "Detail")
    private val recentRunsTable = JBTable(recentRunsModel)

    // Tab 4: Setup & Doctor
    private val binaryStatusLabel = JBLabel("Binary: checking...")
    private val binaryPathLabel = JBLabel("")
    private val installBinaryButton = JButton("Install / Update Berth")
    private val setupHooksButton = JButton("Setup Hooks")
    private val removeHooksButton = JButton("Remove Hooks")
    private val openTuiSetupButton = JButton("Open berth top in Terminal")
    private val hooksModel = readOnlyTableModel("Agent", "Status", "Details")
    private val hooksTable = JBTable(hooksModel)
    private val doctorModel = readOnlyTableModel("Check", "Status", "Summary")
    private val doctorTable = JBTable(doctorModel)

    init {
        border = JBUI.Borders.empty(8)

        add(buildHeader(), BorderLayout.NORTH)

        val tabs = JBTabbedPane()
        tabs.addTab("Queue & Leases", buildQueueTab())
        tabs.addTab("Learned P90", buildWeightsTab())
        tabs.addTab("Telemetry & Shadow", buildTelemetryTab())
        tabs.addTab("Setup & Doctor", buildSetupTab())
        add(tabs, BorderLayout.CENTER)

        wireActions()

        renderState(service.getState())
        subscription = service.addListener { next -> renderState(next) }
        service.refreshAsync(forceDoctor = false)
    }

    private fun buildHeader(): JPanel {
        val header = JPanel(BorderLayout())
        header.border = JBUI.Borders.emptyBottom(8)

        val left = JPanel(FlowLayout(FlowLayout.LEFT, 8, 0))
        val title = JBLabel("Berth").apply {
            font = font.deriveFont(Font.BOLD, font.size2D + 2f)
        }
        left.add(title)
        left.add(pressureLabel)

        val right = JPanel(FlowLayout(FlowLayout.RIGHT, 4, 0))
        right.add(openTuiHeaderButton)
        right.add(refreshButton)

        header.add(left, BorderLayout.WEST)
        header.add(right, BorderLayout.EAST)
        return header
    }

    private fun buildQueueTab(): JPanel {
        val content = JPanel()
        content.layout = BoxLayout(content, BoxLayout.Y_AXIS)
        content.border = JBUI.Borders.empty(6)

        daemonNoticeLabel.foreground = JBColor.ORANGE
        daemonNoticeLabel.isVisible = false
        content.add(daemonNoticeLabel)

        val capPanel = JPanel(GridLayout(0, 1, 4, 4))
        capPanel.border = JBUI.Borders.emptyBottom(10)
        budgetBar.isStringPainted = true
        ramBar.isStringPainted = true
        cpuBar.isStringPainted = true
        capPanel.add(policyLabel)
        capPanel.add(budgetLabel)
        capPanel.add(budgetBar)
        capPanel.add(ramLabel)
        capPanel.add(ramBar)
        capPanel.add(cpuLabel)
        capPanel.add(cpuBar)
        capPanel.add(swapLabel)
        content.add(capPanel)

        configureTable(runningTable)
        content.add(sectionTitle("Running Jobs"))
        content.add(JBScrollPane(runningTable).apply { preferredSize = JBUI.size(360, 95) })
        content.add(Box.createVerticalStrut(10))

        configureTable(leasesTable)
        leasesTable.selectionModel.selectionMode = ListSelectionModel.SINGLE_SELECTION
        val leaseHeader = JPanel(BorderLayout())
        leaseHeader.add(sectionTitle("Active Stack Leases"), BorderLayout.WEST)
        leaseHeader.add(releaseLeaseButton, BorderLayout.EAST)
        content.add(leaseHeader)
        content.add(JBScrollPane(leasesTable).apply { preferredSize = JBUI.size(360, 95) })
        content.add(Box.createVerticalStrut(10))

        configureTable(waitingTable)
        waitingTable.selectionModel.selectionMode = ListSelectionModel.SINGLE_SELECTION
        val waitingHeader = JPanel(BorderLayout())
        waitingHeader.add(sectionTitle("Waiting Queue"), BorderLayout.WEST)
        val waitingActions = JPanel(FlowLayout(FlowLayout.RIGHT, 4, 0))
        waitingActions.add(bumpWaiterButton)
        waitingActions.add(forceWaiterButton)
        waitingHeader.add(waitingActions, BorderLayout.EAST)
        content.add(waitingHeader)
        content.add(JBScrollPane(waitingTable).apply { preferredSize = JBUI.size(360, 95) })

        val wrapper = JPanel(BorderLayout())
        wrapper.add(JBScrollPane(content), BorderLayout.CENTER)
        return wrapper
    }

    private fun buildWeightsTab(): JPanel {
        val root = JPanel(BorderLayout(0, 8))
        root.border = JBUI.Borders.empty(6)

        val top = JPanel(BorderLayout())
        top.add(learnedSummaryLabel, BorderLayout.WEST)
        top.add(resetStatsButton, BorderLayout.EAST)
        root.add(top, BorderLayout.NORTH)

        configureTable(learnedTable)
        learnedTable.rowSorter = TableRowSorter(learnedModel)
        root.add(JBScrollPane(learnedTable), BorderLayout.CENTER)
        return root
    }

    private fun buildTelemetryTab(): JPanel {
        val content = JPanel()
        content.layout = BoxLayout(content, BoxLayout.Y_AXIS)
        content.border = JBUI.Borders.empty(6)

        content.add(telemetryModeLabel)
        content.add(Box.createVerticalStrut(6))

        configureTable(telemetryKvTable)
        content.add(sectionTitle("Summary"))
        content.add(JBScrollPane(telemetryKvTable).apply { preferredSize = JBUI.size(360, 145) })
        content.add(Box.createVerticalStrut(10))

        configureTable(recentRunsTable)
        content.add(sectionTitle("Recent Runs"))
        content.add(JBScrollPane(recentRunsTable).apply { preferredSize = JBUI.size(360, 180) })

        val wrapper = JPanel(BorderLayout())
        wrapper.add(JBScrollPane(content), BorderLayout.CENTER)
        return wrapper
    }

    private fun buildSetupTab(): JPanel {
        val content = JPanel()
        content.layout = BoxLayout(content, BoxLayout.Y_AXIS)
        content.border = JBUI.Borders.empty(6)

        val binPanel = JPanel(GridLayout(0, 1, 4, 4))
        binPanel.add(sectionTitle("Berth CLI Binary"))
        binPanel.add(binaryStatusLabel)
        binPanel.add(binaryPathLabel)
        content.add(binPanel)

        val btnRow = JPanel(FlowLayout(FlowLayout.LEFT, 6, 4))
        btnRow.add(installBinaryButton)
        btnRow.add(setupHooksButton)
        btnRow.add(removeHooksButton)
        btnRow.add(openTuiSetupButton)
        content.add(btnRow)
        content.add(Box.createVerticalStrut(8))

        configureTable(hooksTable)
        content.add(sectionTitle("Agent Hooks & Skills"))
        content.add(JBScrollPane(hooksTable).apply { preferredSize = JBUI.size(360, 120) })
        content.add(Box.createVerticalStrut(10))

        configureTable(doctorTable)
        content.add(sectionTitle("Doctor Checks"))
        content.add(JBScrollPane(doctorTable).apply { preferredSize = JBUI.size(360, 150) })

        val wrapper = JPanel(BorderLayout())
        wrapper.add(JBScrollPane(content), BorderLayout.CENTER)
        return wrapper
    }

    private fun wireActions() {
        refreshButton.addActionListener {
            refreshButton.isEnabled = false
            service.refreshAsync(forceDoctor = true) {
                refreshButton.isEnabled = true
            }
        }

        val launchTui = { BerthTerminalLauncher.openBerthTop(project) }
        openTuiHeaderButton.addActionListener { launchTui() }
        openTuiSetupButton.addActionListener { launchTui() }

        releaseLeaseButton.addActionListener {
            val row = leasesTable.selectedRow
            if (row < 0 || row >= currentLeases.size) {
                Messages.showInfoMessage(project, "Select an active stack lease to release.", "Berth")
                return@addActionListener
            }
            val lease = currentLeases[row]
            val answer = Messages.showYesNoDialog(
                project,
                "Release stack lease \"${lease.label}\" (non-blocking)?",
                "Release Berth Stack Lease",
                "Release",
                "Cancel",
                Messages.getQuestionIcon()
            )
            if (answer == Messages.YES) {
                service.releaseLeaseAsync(project, lease.label, lease.shadow)
            }
        }

        waitingTable.selectionModel.addListSelectionListener {
            updateWaitingActionButtons()
        }

        bumpWaiterButton.addActionListener {
            val waiter = selectedWaiter()
            if (waiter == null) {
                Messages.showInfoMessage(project, "Select a waiting job to bump to #1.", "Berth")
                return@addActionListener
            }
            if (waiter.id <= 0L) {
                Messages.showWarningDialog(project, "The running berth daemon does not support queue overrides.", "Berth")
                return@addActionListener
            }
            service.bumpWaiterAsync(project, waiter.id)
        }

        forceWaiterButton.addActionListener {
            val waiter = selectedWaiter()
            if (waiter == null) {
                Messages.showInfoMessage(project, "Select a waiting job to force-start.", "Berth")
                return@addActionListener
            }
            if (waiter.id <= 0L) {
                Messages.showWarningDialog(project, "The running berth daemon does not support queue overrides.", "Berth")
                return@addActionListener
            }
            val st = currentStatus
            val budgetInfo = if (st != null) {
                "Current budget: ${formatGB(st.heldMB)} / ${formatGB(st.budgetMB)} GB held, " +
                    "memory pressure: ${st.memory.pressure} (${st.memory.freePct}% free)."
            } else {
                "This bypasses budget, settle, memory pressure, and CPU gates."
            }
            val answer = Messages.showYesNoDialog(
                project,
                "Force-start \"${waiter.label}\" (${formatGB(waiter.estimateMB)} GB) immediately?\n" +
                    "$budgetInfo\nRuntime --max-memory and critical-pressure protections remain active.",
                "Force-Start Berth Queued Job",
                "Force Run",
                "Cancel",
                Messages.getWarningIcon()
            )
            if (answer == Messages.YES) {
                service.forceWaiterAsync(project, waiter.id)
            }
        }

        resetStatsButton.addActionListener {
            val answer = Messages.showYesNoDialog(
                project,
                "Reset all learned Berth P90 memory weights? Future runs will re-learn peaks from scratch.",
                "Reset Learned Memory Weights",
                "Reset",
                "Cancel",
                Messages.getWarningIcon()
            )
            if (answer == Messages.YES) {
                service.resetStatsAsync(project)
            }
        }

        installBinaryButton.addActionListener {
            installBinaryButton.isEnabled = false
            service.installBinaryAsync(project) {
                installBinaryButton.isEnabled = true
            }
        }

        setupHooksButton.addActionListener {
            service.setupHooksAsync(project, remove = false)
        }

        removeHooksButton.addActionListener {
            val answer = Messages.showYesNoDialog(
                project,
                "Remove Berth hooks and skills from Claude Code, Codex, and Antigravity configs?",
                "Remove Berth Agent Hooks",
                "Remove",
                "Cancel",
                Messages.getQuestionIcon()
            )
            if (answer == Messages.YES) {
                service.setupHooksAsync(project, remove = true)
            }
        }
    }

    private fun renderState(state: BerthViewState) {
        val st = state.status
        currentStatus = st
        val bin = state.binary

        // Header badge
        if (st != null) {
            pressureLabel.text = "Pressure: ${st.memory.pressure}"
            pressureLabel.foreground = when (st.memory.pressure) {
                "normal" -> JBColor(0x2EA043, 0x3FB950)
                "warn" -> JBColor.ORANGE
                "critical" -> JBColor.RED
                else -> JBColor.foreground()
            }
        } else {
            pressureLabel.text = state.statusBar.text
            pressureLabel.foreground = when (state.statusBar.tone) {
                StatusBarTone.ERROR -> JBColor.RED
                StatusBarTone.WARNING -> JBColor.ORANGE
                StatusBarTone.NORMAL -> JBColor.foreground()
            }
        }

        // Daemon error or missing binary notice
        val notice = when {
            bin.status == BinaryStatus.UNSUPPORTED ->
                "Unsupported platform ${bin.platform}/${bin.arch}; Berth supports macOS and Linux."
            bin.status == BinaryStatus.MISSING ->
                "Berth binary not installed. Open Setup & Doctor to install v${bin.expectedVersion}."
            !state.error.isNullOrBlank() -> "Daemon status unavailable: ${state.error}"
            else -> null
        }
        daemonNoticeLabel.text = notice.orEmpty()
        daemonNoticeLabel.isVisible = notice != null

        // Capacity bars
        if (st != null) {
            val pct = budgetPercent(st)
            val freePct = st.memory.freePct.coerceIn(0, 100)
            val usedPct = 100 - freePct

            policyLabel.text = "Policy: ${st.policy} · ${st.mode}"
            budgetLabel.text = "Shared Budget: ${formatGB(st.heldMB)} / ${formatGB(st.budgetMB)} GB (${formatGB(st.remainingMB)} GB left)"
            budgetBar.value = pct
            budgetBar.string = "$pct%"

            ramLabel.text = "Host Memory: $freePct% free (min ${st.minFreePct}%)"
            ramBar.value = usedPct
            ramBar.string = "$usedPct% used"

            val rawCpu = st.cpuPct ?: if (st.memory.cpuSupported) st.memory.cpuPct else null
            if (rawCpu != null) {
                val cpuPct = rawCpu.coerceIn(0, 100)
                val cores = if (st.cpus > 0) st.cpus else st.memory.cpus
                val coresPart = if (cores > 0) " · $cores ${if (cores == 1) "core" else "cores"}" else ""
                val gatePart = when {
                    st.maxCpuPct > 0 -> " (gate ≤ ${st.maxCpuPct}%)"
                    else -> " (gate off)"
                }
                val over = st.maxCpuPct > 0 && cpuPct > st.maxCpuPct
                cpuLabel.text = "CPU Load: $cpuPct%$coresPart$gatePart${if (over) " [BUSY]" else ""}"
                cpuLabel.foreground = when {
                    over -> JBColor.RED
                    st.maxCpuPct > 0 && cpuPct >= st.maxCpuPct - 15 -> JBColor.ORANGE
                    else -> JBColor.foreground()
                }
                cpuBar.value = cpuPct
                cpuBar.string = "$cpuPct% busy"
                cpuLabel.isVisible = true
                cpuBar.isVisible = true
            } else {
                cpuLabel.isVisible = false
                cpuBar.isVisible = false
            }

            swapLabel.text = if (st.swap.isNotBlank()) "Swap: ${st.swap}" else ""
            swapLabel.isVisible = st.swap.isNotBlank()
        } else {
            policyLabel.text = "Policy: ${state.stats?.policy ?: "learned"}"
            budgetLabel.text = "Shared Budget: No active daemon status"
            budgetBar.value = 0
            budgetBar.string = "—"
            ramLabel.text = "Host Memory: Unavailable"
            ramBar.value = 0
            ramBar.string = "—"
            cpuLabel.isVisible = false
            cpuBar.isVisible = false
            swapLabel.isVisible = false
        }

        // Running jobs
        runningModel.rowCount = 0
        for (job in st?.running.orEmpty()) {
            val mem = if (job.currentMB > 0) {
                "live ${formatGB(job.currentMB)} / est ${formatGB(job.estimateMB)} GB (${sourceBadgeLabel(job.estimateSource)})"
            } else {
                "est ${formatGB(job.estimateMB)} GB (${sourceBadgeLabel(job.estimateSource)})"
            }
            val baseSrc = job.source.ifBlank { "cli" }
            val tags = ArrayList<String>()
            if (job.nonBlocking) tags.add("non-blocking")
            if (job.forced) tags.add("forced")
            if (job.inheritedFrom.isNotBlank()) tags.add("inherited: ${job.inheritedFrom}")
            val src = if (tags.isNotEmpty()) "$baseSrc (${tags.joinToString(", ")})" else baseSrc
            runningModel.addRow(arrayOf(job.label, mem, src, formatDurationShort(job.elapsedSec)))
        }

        // Active leases
        currentLeases = st?.leases.orEmpty()
        leasesModel.rowCount = 0
        for (lease in currentLeases) {
            val baseKind = if (lease.shadow) "shadow" else "active"
            val kind = if (lease.forced) "$baseKind, forced" else baseKind
            leasesModel.addRow(
                arrayOf(
                    lease.label,
                    "non-blocking",
                    kind,
                    "held ${formatDurationShort(lease.heldSec)} / exp ${formatDurationShort(lease.expiresInSec)}"
                )
            )
        }
        releaseLeaseButton.isEnabled = currentLeases.isNotEmpty()

        // Waiting queue
        val prevSelectedWaiterId = selectedWaiter()?.id ?: 0L
        currentWaiters = st?.waiting.orEmpty()
        waitingModel.rowCount = 0
        for (w in currentWaiters) {
            val prio = if (w.promoted) "${w.priority}, promoted" else w.priority
            waitingModel.addRow(
                arrayOf(
                    "#${w.position}",
                    w.label,
                    prio,
                    "${formatGB(w.estimateMB)} GB",
                    w.reason
                )
            )
        }
        if (prevSelectedWaiterId > 0L) {
            val idx = currentWaiters.indexOfFirst { it.id == prevSelectedWaiterId }
            if (idx >= 0) {
                waitingTable.setRowSelectionInterval(idx, idx)
            }
        }
        updateWaitingActionButtons()

        // Learned P90
        val stats = state.stats
        val shownLearned = stats?.learned?.size ?: 0
        val totalLearned = maxOf(stats?.learnedTotalCount ?: shownLearned, shownLearned)
        learnedSummaryLabel.text = if (totalLearned > shownLearned) {
            "Min ${stats?.minSamples ?: 3} samples for P90 (showing top $shownLearned of $totalLearned commands)."
        } else {
            "Min ${stats?.minSamples ?: 3} samples for P90 ($totalLearned commands)."
        }
        learnedModel.rowCount = 0
        for (item in stats?.learned.orEmpty()) {
            learnedModel.addRow(
                arrayOf(
                    item.display.ifBlank { item.label },
                    item.sampleCount,
                    "${formatGB(item.estimateMB)} GB",
                    "${formatGB(item.lastPeakMB)} GB",
                    sourceBadgeLabel(item.estimateSource)
                )
            )
        }
        resetStatsButton.isEnabled = (stats?.learned?.isNotEmpty() == true)

        // Telemetry & Shadow
        renderTelemetry(stats)

        // Setup & Doctor
        binaryStatusLabel.text = when (bin.status) {
            BinaryStatus.READY -> "Status: Ready (v${bin.version ?: "unknown"}, ${bin.platform}/${bin.arch})"
            BinaryStatus.OUTDATED -> "Status: Update available (installed ${bin.version ?: "unknown"} -> v${bin.expectedVersion})"
            BinaryStatus.MISSING -> "Status: Missing (install v${bin.expectedVersion} for ${bin.platform}/${bin.arch})"
            BinaryStatus.UNSUPPORTED -> "Status: Unsupported platform (${bin.platform}/${bin.arch})"
        }
        binaryPathLabel.text = "Path: ${bin.path ?: "not installed"}  |  BERTH_HOME: ${bin.berthHome}"
        installBinaryButton.isEnabled = bin.status != BinaryStatus.UNSUPPORTED
        installBinaryButton.text = when (bin.status) {
            BinaryStatus.MISSING -> "Install Berth"
            BinaryStatus.OUTDATED -> "Update Berth"
            else -> "Reinstall / Update"
        }

        val canSetup = bin.status == BinaryStatus.READY || bin.status == BinaryStatus.OUTDATED
        val checks = state.doctor?.checks.orEmpty()
        val byId = checks.associateBy { it.id }

        hooksModel.rowCount = 0
        var anyInstalled = false
        val agentRows = listOf(
            Triple("hook.claude", "Claude Code", "Claude Code"),
            Triple("hook.codex", "Codex", "Codex"),
            Triple("hook.agy", "Antigravity (agy)", "Antigravity (agy)"),
            Triple("skills", "Agent Skills", "Agent Skills")
        )
        for ((id, name, _) in agentRows) {
            val check = byId[id]
            val installed = check?.installed == true
            if (installed) anyInstalled = true
            val statusText = if (installed) "active" else "not set"
            val summary = check?.summary ?: if (bin.status == BinaryStatus.MISSING) "Install berth binary first" else "Unknown"
            hooksModel.addRow(arrayOf(name, statusText, summary))
        }
        setupHooksButton.isEnabled = canSetup
        removeHooksButton.isEnabled = canSetup && anyInstalled
        openTuiSetupButton.isEnabled = canSetup
        openTuiHeaderButton.isEnabled = canSetup

        doctorModel.rowCount = 0
        for (c in checks) {
            doctorModel.addRow(arrayOf(c.id, c.status.uppercase(Locale.US), c.summary))
        }
    }

    private fun renderTelemetry(stats: StatsResponse?) {
        telemetryKvModel.rowCount = 0
        recentRunsModel.rowCount = 0

        if (stats == null) {
            telemetryModeLabel.text = "No telemetry recorded yet."
            telemetryKvModel.addRow(arrayOf("Mode", "berth"))
            telemetryKvModel.addRow(arrayOf("Runs recorded", "0"))
            return
        }

        val tel = stats.telemetry
        val sh = stats.shadow
        val isShadow = sh.totalRuns > 0 && tel.totalRuns == 0

        if (isShadow) {
            telemetryModeLabel.text = "Shadow Mode: counterfactual comparison while legacy scheduler remains authoritative."
            val delta = -sh.avgSavedWeightMB
            telemetryKvModel.addRow(arrayOf("Mode", "Shadow (counterfactual)"))
            telemetryKvModel.addRow(arrayOf("Shadow runs", sh.totalRuns.toString()))
            telemetryKvModel.addRow(arrayOf("P90 coverage (<=110%)", String.format(Locale.US, "%.1f%%", sh.coveragePct)))
            telemetryKvModel.addRow(arrayOf("Avg weight delta vs static", "${if (delta >= 0) "+" else ""}$delta MB"))
            telemetryKvModel.addRow(arrayOf("Counterfactual waits", sh.wouldWaitCount.toString()))
            telemetryKvModel.addRow(arrayOf("Critical excursions", sh.criticalExcursions.toString()))

            for (e in sh.recent.sortedByDescending { it.timestamp }.take(10)) {
                val outcome = if (e.berthWouldAdmit) "would admit" else "would wait"
                val detail = e.berthWaitReason.ifBlank {
                    "${sourceBadgeLabel(e.berthEstimateSource)} · legacy ${formatGB(e.heavyRunWeightMB)} GB"
                }
                recentRunsModel.addRow(
                    arrayOf(e.label, "${formatGB(e.berthEstimateMB)} GB", "${formatGB(e.peakMB)} GB", outcome, detail)
                )
            }
        } else {
            telemetryModeLabel.text = "Live scheduling accuracy and pressure excursion metrics."
            val avgWaitSec = if (tel.totalRuns > 0) (tel.totalWaitMs / tel.totalRuns / 1000L).toInt() else 0
            telemetryKvModel.addRow(arrayOf("Mode", "Berth (${stats.policy})"))
            telemetryKvModel.addRow(arrayOf("Total runs", "${tel.totalRuns} (${tel.learnedRuns} P90 / ${tel.staticRuns} static)"))
            telemetryKvModel.addRow(
                arrayOf(
                    "P90 coverage (<=110%)",
                    if (tel.totalRuns > 0) String.format(Locale.US, "%.1f%%", tel.coveragePct) else "—"
                )
            )
            telemetryKvModel.addRow(arrayOf("Avg abs error", "${tel.avgErrorMB} MB"))
            telemetryKvModel.addRow(
                arrayOf(
                    "Wait time (total / avg)",
                    "${formatDurationShort((tel.totalWaitMs / 1000L).toInt())} / ${formatDurationShort(avgWaitSec)}"
                )
            )
            telemetryKvModel.addRow(arrayOf("Critical excursions", tel.criticalExcursions.toString()))

            for (e in tel.recent.sortedByDescending { it.timestamp }.take(10)) {
                val detail = "${sourceBadgeLabel(e.estimateSource)} · wait ${formatDurationShort((e.waitMs / 1000L).toInt())}"
                recentRunsModel.addRow(
                    arrayOf(e.label, "${formatGB(e.estimateMB)} GB", "${formatGB(e.peakMB)} GB", e.outcome, detail)
                )
            }
        }
    }

    private fun selectedWaiter(): WaiterSnapshot? {
        val row = waitingTable.selectedRow
        if (row < 0 || row >= currentWaiters.size) return null
        return currentWaiters[row]
    }

    private fun updateWaitingActionButtons() {
        val hasSupportedWaiters = currentWaiters.any { it.id > 0L }
        bumpWaiterButton.isVisible = hasSupportedWaiters
        forceWaiterButton.isVisible = hasSupportedWaiters
        val sel = selectedWaiter()
        val hasId = sel != null && sel.id > 0L
        bumpWaiterButton.isEnabled = hasId && !(sel!!.position == 1 && sel.promoted)
        forceWaiterButton.isEnabled = hasId
    }

    private fun sectionTitle(text: String): JBLabel = JBLabel(text).apply {
        font = font.deriveFont(Font.BOLD)
        border = JBUI.Borders.empty(4, 0)
    }

    private fun configureTable(table: JBTable) {
        table.setShowGrid(false)
        table.fillsViewportHeight = true
        table.autoCreateRowSorter = false
    }

    private fun readOnlyTableModel(vararg columns: String): DefaultTableModel =
        object : DefaultTableModel(columns, 0) {
            override fun isCellEditable(row: Int, column: Int): Boolean = false
        }

    override fun dispose() {
        Disposer.dispose(subscription)
    }
}
