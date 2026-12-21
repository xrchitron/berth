package com.github.xrchitron.berth

import com.intellij.notification.NotificationGroupManager
import com.intellij.notification.NotificationType
import com.intellij.openapi.Disposable
import com.intellij.openapi.application.ApplicationManager
import com.intellij.openapi.project.Project
import com.intellij.util.concurrency.AppExecutorUtil
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.ScheduledFuture
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicReference

class BerthService : Disposable {
    companion object {
        private const val DOCTOR_REFRESH_INTERVAL_MS = 60_000L

        fun getInstance(): BerthService =
            ApplicationManager.getApplication().getService(BerthService::class.java)
    }

    private val cli = BerthCliClient()
    private val listeners = CopyOnWriteArrayList<(BerthViewState) -> Unit>()
    private val refreshing = AtomicBoolean(false)
    private val actionBusy = AtomicBoolean(false)
    private val disposed = AtomicBoolean(false)

    @Volatile
    private var lastDoctorAtMs: Long = 0L

    @Volatile
    private var pollTask: ScheduledFuture<*>? = null

    private val stateRef: AtomicReference<BerthViewState>

    init {
        val settings = BerthSettingsState.getInstance()
        val berthHome = cli.resolveBerthHome(settings.berthHome)
        val target = BerthBinaryInstaller.resolvePlatformTarget()
        val initBinary = BinaryState(
            status = if (target != null) BinaryStatus.MISSING else BinaryStatus.UNSUPPORTED,
            path = null,
            version = null,
            expectedVersion = PLUGIN_VERSION,
            platform = BerthBinaryInstaller.normalizeOsName(),
            arch = BerthBinaryInstaller.normalizeArchName(),
            berthHome = berthHome
        )
        stateRef = AtomicReference(
            BerthViewState(
                binary = initBinary,
                status = null,
                stats = null,
                doctor = null,
                statusBar = deriveStatusBar(initBinary, null, null),
                lastUpdatedAtMs = null,
                error = null
            )
        )
        restartPolling()
        refreshAsync(forceDoctor = true)
    }

    fun getState(): BerthViewState = stateRef.get()

    fun addListener(listener: (BerthViewState) -> Unit): Disposable {
        listeners.add(listener)
        return Disposable { listeners.remove(listener) }
    }

    fun onSettingsChanged() {
        restartPolling()
        refreshAsync(forceDoctor = true)
    }

    private fun restartPolling() {
        pollTask?.cancel(false)
        pollTask = null
        if (disposed.get()) return
        val intervalMs = BerthSettingsState.getInstance().pollIntervalMs.toLong()
        pollTask = AppExecutorUtil.getAppScheduledExecutorService().scheduleWithFixedDelay(
            {
                if (!disposed.get()) {
                    refreshBlocking(forceDoctor = false)
                }
            },
            intervalMs,
            intervalMs,
            TimeUnit.MILLISECONDS
        )
    }

    fun refreshAsync(forceDoctor: Boolean = false, onDone: ((BerthViewState) -> Unit)? = null) {
        if (disposed.get()) return
        AppExecutorUtil.getAppExecutorService().execute {
            val next = refreshBlocking(forceDoctor)
            if (onDone != null) {
                ApplicationManager.getApplication().invokeLater {
                    onDone(next)
                }
            }
        }
    }

    fun refreshBlocking(forceDoctor: Boolean = false): BerthViewState {
        if (!refreshing.compareAndSet(false, true)) {
            return stateRef.get()
        }
        try {
            val settings = BerthSettingsState.getInstance()
            val binaryPath = cli.findBerthBinary(settings.binaryPath, settings.berthHome)
            val binary = cli.inspectBinary(binaryPath, settings.berthHome)

            if (binaryPath == null || binary.status == BinaryStatus.MISSING || binary.status == BinaryStatus.UNSUPPORTED) {
                val next = BerthViewState(
                    binary = binary,
                    status = null,
                    stats = null,
                    doctor = null,
                    statusBar = deriveStatusBar(binary, null, null),
                    lastUpdatedAtMs = System.currentTimeMillis(),
                    error = null
                )
                publishState(next)
                return next
            }

            val prev = stateRef.get()
            val now = System.currentTimeMillis()
            val shouldRunDoctor = forceDoctor || prev.doctor == null || (now - lastDoctorAtMs) >= DOCTOR_REFRESH_INTERVAL_MS

            val (nextStatus, statusErr) = cli.fetchStatus(binaryPath, settings.berthHome)
            val nextStats = cli.fetchStats(binaryPath, settings.berthHome) ?: prev.stats
            val nextDoctor = if (shouldRunDoctor) {
                cli.fetchDoctor(binaryPath, settings.berthHome)?.also {
                    lastDoctorAtMs = System.currentTimeMillis()
                } ?: prev.doctor
            } else {
                prev.doctor
            }

            val next = BerthViewState(
                binary = binary,
                status = nextStatus,
                stats = nextStats,
                doctor = nextDoctor,
                statusBar = deriveStatusBar(binary, nextStatus, statusErr),
                lastUpdatedAtMs = System.currentTimeMillis(),
                error = statusErr
            )
            publishState(next)
            return next
        } finally {
            refreshing.set(false)
        }
    }

    fun installBinaryAsync(project: Project?, onDone: ((ActionResult) -> Unit)? = null) {
        runActionAsync(project, onDone) {
            val settings = BerthSettingsState.getInstance()
            val installed = BerthBinaryInstaller.installBerthBinary(
                version = PLUGIN_VERSION,
                berthHomeOverride = settings.berthHome
            )
            val nextState = refreshBlocking(forceDoctor = true)
            ActionResult(
                ok = true,
                message = "Installed berth v${installed.version} to ${installed.binaryPath} (SHA-256 verified).",
                state = nextState
            )
        }
    }

    fun setupHooksAsync(project: Project?, remove: Boolean, onDone: ((ActionResult) -> Unit)? = null) {
        runActionAsync(project, onDone) {
            val settings = BerthSettingsState.getInstance()
            val binaryPath = stateRef.get().binary.path
                ?: cli.findBerthBinary(settings.binaryPath, settings.berthHome)
                ?: return@runActionAsync ActionResult(
                    ok = false,
                    message = "Install the berth binary first.",
                    state = stateRef.get()
                )

            val (parsed, res) = cli.runSetup(binaryPath, remove, settings.berthHome)
            val nextState = refreshBlocking(forceDoctor = true)
            if (res.exitCode != 0 || (parsed != null && !parsed.ok)) {
                val cmdLabel = if (remove) "berth setup --remove" else "berth setup"
                ActionResult(
                    ok = false,
                    message = res.stderr.trim().ifEmpty { "$cmdLabel failed (exit ${res.exitCode})." },
                    state = nextState,
                    setup = parsed
                )
            } else {
                val msg = if (remove) {
                    "Removed Berth hooks and skills cleanly."
                } else {
                    val active = parsed?.agents.orEmpty().filter { !it.skipped }
                    val skipped = parsed?.agents.orEmpty().filter { it.skipped }
                    val notes = active.map { it.note.trim() }.filter { it.isNotEmpty() }
                    when {
                        active.isEmpty() && !parsed?.summary.isNullOrBlank() -> parsed!!.summary
                        notes.isNotEmpty() -> "Agent hooks configured. ${notes.joinToString(" ")}"
                        skipped.isNotEmpty() -> "Agent hooks configured (skipped absent: ${skipped.joinToString(", ") { it.agent }})."
                        else -> "Agent hooks and skills configured."
                    }
                }
                ActionResult(ok = true, message = msg, state = nextState, setup = parsed)
            }
        }
    }

    fun releaseLeaseAsync(
        project: Project?,
        label: String,
        shadow: Boolean,
        onDone: ((ActionResult) -> Unit)? = null
    ) {
        runActionAsync(project, onDone) {
            val trimmed = label.trim()
            if (trimmed.isEmpty()) {
                return@runActionAsync ActionResult(false, "Lease label is required.", stateRef.get())
            }
            val settings = BerthSettingsState.getInstance()
            val binaryPath = stateRef.get().binary.path
                ?: cli.findBerthBinary(settings.binaryPath, settings.berthHome)
                ?: return@runActionAsync ActionResult(false, "berth binary not found.", stateRef.get())

            val res = cli.runReleaseLease(binaryPath, trimmed, shadow, settings.berthHome)
            val nextState = refreshBlocking(forceDoctor = false)
            if (res.exitCode != 0) {
                ActionResult(
                    ok = false,
                    message = res.stderr.trim().ifEmpty { "Failed to release lease \"$trimmed\"." },
                    state = nextState
                )
            } else {
                ActionResult(ok = true, message = "Released lease \"$trimmed\".", state = nextState)
            }
        }
    }

    fun bumpWaiterAsync(
        project: Project?,
        waiterId: Long,
        onDone: ((ActionResult) -> Unit)? = null
    ) {
        runQueueOverrideAsync(project, "bump", waiterId, onDone)
    }

    fun forceWaiterAsync(
        project: Project?,
        waiterId: Long,
        onDone: ((ActionResult) -> Unit)? = null
    ) {
        runQueueOverrideAsync(project, "force", waiterId, onDone)
    }

    private fun runQueueOverrideAsync(
        project: Project?,
        action: String,
        waiterId: Long,
        onDone: ((ActionResult) -> Unit)?
    ) {
        runActionAsync(project, onDone) {
            if (waiterId <= 0L) {
                return@runActionAsync ActionResult(false, "Valid queued job id is required.", stateRef.get())
            }
            val settings = BerthSettingsState.getInstance()
            val binaryPath = stateRef.get().binary.path
                ?: cli.findBerthBinary(settings.binaryPath, settings.berthHome)
                ?: return@runActionAsync ActionResult(false, "berth binary not found.", stateRef.get())

            val (parsed, res) = if (action == "bump") {
                cli.runQueueBump(binaryPath, waiterId, settings.berthHome)
            } else {
                cli.runQueueForce(binaryPath, waiterId, settings.berthHome)
            }
            val nextState = refreshBlocking(forceDoctor = false)
            if (res.exitCode != 0) {
                val msg = parsed?.message?.takeIf { it.isNotBlank() }
                    ?: res.stderr.trim().ifEmpty { "Failed to $action queued job [id:$waiterId]." }
                val isAlreadyFinishedOk = if (parsed?.alreadyFinished == true) {
                    parsed.terminalState == "completed" && parsed.outcome == "ok"
                } else {
                    msg.contains("already finished (ok,", ignoreCase = true)
                }
                ActionResult(
                    ok = false,
                    message = msg,
                    state = nextState,
                    informational = isAlreadyFinishedOk
                )
            } else {
                val fallback = if (parsed?.alreadyRunning == true) {
                    if (parsed.label.isNotBlank()) {
                        "Job \"${parsed.label}\" [id:$waiterId] is already running."
                    } else {
                        "Job [id:$waiterId] is already running."
                    }
                } else if (action == "bump") {
                    "Bumped queued job [id:$waiterId]."
                } else {
                    "Force-started queued job [id:$waiterId]."
                }
                val msg = parsed?.message?.takeIf { it.isNotBlank() } ?: fallback
                ActionResult(ok = true, message = msg, state = nextState)
            }
        }
    }

    fun resetStatsAsync(project: Project?, onDone: ((ActionResult) -> Unit)? = null) {
        runActionAsync(project, onDone) {
            val settings = BerthSettingsState.getInstance()
            val binaryPath = stateRef.get().binary.path
                ?: cli.findBerthBinary(settings.binaryPath, settings.berthHome)
                ?: return@runActionAsync ActionResult(false, "berth binary not found.", stateRef.get())

            val res = cli.runResetStats(binaryPath, settings.berthHome)
            val nextState = refreshBlocking(forceDoctor = false)
            if (res.exitCode != 0) {
                ActionResult(
                    ok = false,
                    message = res.stderr.trim().ifEmpty { "Failed to reset learned memory weights." },
                    state = nextState
                )
            } else {
                ActionResult(ok = true, message = "Learned memory weights reset.", state = nextState)
            }
        }
    }

    fun currentBinaryAndHome(): Pair<String?, String> {
        val settings = BerthSettingsState.getInstance()
        val home = cli.resolveBerthHome(settings.berthHome)
        val bin = stateRef.get().binary.path ?: cli.findBerthBinary(settings.binaryPath, settings.berthHome)
        return Pair(bin, home)
    }

    private fun runActionAsync(
        project: Project?,
        onDone: ((ActionResult) -> Unit)?,
        block: () -> ActionResult
    ) {
        if (!actionBusy.compareAndSet(false, true)) {
            val busyResult = ActionResult(false, "Another Berth action is already in progress.", stateRef.get())
            if (onDone != null) {
                ApplicationManager.getApplication().invokeLater { onDone(busyResult) }
            }
            return
        }
        AppExecutorUtil.getAppExecutorService().execute {
            val result = try {
                block()
            } catch (err: Exception) {
                ActionResult(
                    ok = false,
                    message = err.message ?: err.toString(),
                    state = refreshBlocking(forceDoctor = false)
                )
            } finally {
                actionBusy.set(false)
            }

            ApplicationManager.getApplication().invokeLater {
                notifyBalloon(project, result.message, result.ok || result.informational)
                onDone?.invoke(result)
            }
        }
    }

    fun notifyBalloon(project: Project?, message: String, ok: Boolean) {
        runCatching {
            val group = NotificationGroupManager.getInstance().getNotificationGroup("Berth")
            val type = if (ok) NotificationType.INFORMATION else NotificationType.ERROR
            group.createNotification("Berth", message, type).notify(project)
        }
    }

    private fun publishState(next: BerthViewState) {
        stateRef.set(next)
        if (disposed.get()) return
        ApplicationManager.getApplication().invokeLater {
            if (!disposed.get()) {
                for (listener in listeners) {
                    runCatching { listener(next) }
                }
            }
        }
    }

    override fun dispose() {
        disposed.set(true)
        pollTask?.cancel(false)
        pollTask = null
        listeners.clear()
    }
}
