package com.github.xrchitron.berth

import com.intellij.openapi.application.ApplicationManager
import com.intellij.openapi.components.PersistentStateComponent
import com.intellij.openapi.components.State
import com.intellij.openapi.components.Storage

@State(
    name = "BerthSettingsState",
    storages = [Storage("berth.xml")]
)
class BerthSettingsState : PersistentStateComponent<BerthSettingsState.State> {

    data class State(
        var binaryPath: String = "",
        var berthHome: String = "",
        var pollIntervalMs: Int = DEFAULT_POLL_INTERVAL_MS
    )

    private var myState = State()

    override fun getState(): State = myState

    override fun loadState(state: State) {
        myState = State(
            binaryPath = state.binaryPath.trim(),
            berthHome = state.berthHome.trim(),
            pollIntervalMs = clampPollInterval(state.pollIntervalMs)
        )
    }

    var binaryPath: String
        get() = myState.binaryPath
        set(value) {
            myState.binaryPath = value.trim()
        }

    var berthHome: String
        get() = myState.berthHome
        set(value) {
            myState.berthHome = value.trim()
        }

    var pollIntervalMs: Int
        get() = clampPollInterval(myState.pollIntervalMs)
        set(value) {
            myState.pollIntervalMs = clampPollInterval(value)
        }

    companion object {
        const val DEFAULT_POLL_INTERVAL_MS = 5000
        const val MIN_POLL_INTERVAL_MS = 1000
        const val MAX_POLL_INTERVAL_MS = 60000

        fun clampPollInterval(raw: Int): Int =
            raw.coerceIn(MIN_POLL_INTERVAL_MS, MAX_POLL_INTERVAL_MS)

        fun getInstance(): BerthSettingsState =
            ApplicationManager.getApplication().getService(BerthSettingsState::class.java)
    }
}
