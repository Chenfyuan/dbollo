import { describe, expect, it } from 'vitest'
import type { Rollout } from './api'
import { rolloutLine, stepsText } from './pages/MetricGate'

const base: Rollout = {
  id: 1, scope: { app: 'a', env: 'DEV', cluster: 'default', namespace: 'application' }, grayId: 1, releaseId: 2, version: 2,
  mode: 'auto', status: 'running', steps: [1, 10, 50, 100], step: 1, percent: 10, observe: 300, minPasses: 2, passes: 0, fails: 0,
  stepStartedAt: '', lastResult: '', message: '', createdBy: 'admin', createdAt: '', updatedAt: '',
}

describe('metric gate text', () => {
  it('lists the steps', () => {
    expect(stepsText([1, 10, 50, 100])).toBe('1% → 10% → 50% → 100%')
  })
  it('says where an automatic rollout is', () => {
    expect(rolloutLine(base)).toBe('自动放量中：当前 10%，观察通过后放量到 50%')
    expect(rolloutLine({ ...base, step: 2, percent: 50 })).toBe('自动放量中：当前 50%，观察通过后全量')
    expect(rolloutLine({ ...base, status: 'paused', message: '已经 10 分钟拿不到指标' })).toBe('自动放量已暂停：已经 10 分钟拿不到指标')
  })
  it('describes a watch', () => {
    expect(rolloutLine({ ...base, mode: 'watch', lastResult: 'pass' })).toBe('指标门禁：最近一次通过')
    expect(rolloutLine({ ...base, mode: 'watch', status: 'paused', message: '连续 2 次失败' })).toBe('指标门禁判定失败：连续 2 次失败')
    expect(rolloutLine(null)).toBeNull()
  })
})
