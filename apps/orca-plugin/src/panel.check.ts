import { defineCheck } from 'orca/testing'
import {
  makeBusyQueueState,
  makeIdleHealthyState,
  makeSetupNeededState,
  makeShadowEvaluationState
} from './fixtures'

export default defineCheck({
  'busy-queue': {
    persisted: { plugin: { activeTab: 'live' } },
    requests: {
      'berth.view.get': () => makeBusyQueueState(),
      'berth.refresh': () => makeBusyQueueState()
    }
  },
  'idle-healthy': {
    persisted: { plugin: { activeTab: 'live' } },
    requests: {
      'berth.view.get': () => makeIdleHealthyState(),
      'berth.refresh': () => makeIdleHealthyState()
    }
  },
  'learned-weights': {
    persisted: { plugin: { activeTab: 'weights' } },
    requests: {
      'berth.view.get': () => makeBusyQueueState(),
      'berth.refresh': () => makeBusyQueueState()
    }
  },
  'shadow-evaluation': {
    persisted: { plugin: { activeTab: 'telemetry' } },
    requests: {
      'berth.view.get': () => makeShadowEvaluationState(),
      'berth.refresh': () => makeShadowEvaluationState()
    }
  },
  'setup-needed': {
    persisted: { plugin: { activeTab: 'setup' } },
    requests: {
      'berth.view.get': () => makeSetupNeededState(),
      'berth.refresh': () => makeSetupNeededState()
    }
  }
})
