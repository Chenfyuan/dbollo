import { describe, expect, it } from 'vitest'
import { ApiError, nsPath } from './api'
import { fmtTime, timeAgo } from './ui'
import { gateText, grayText } from './pages/NamespacePanel'
import { windowText } from './pages/ReleaseControls'

describe('console helpers', () => {
  it('builds escaped namespace paths', () => {
    expect(nsPath({ app: 'order-service', env: 'PRO', cluster: 'sh/1', namespace: 'risk rules' }))
      .toBe('/api/apps/order-service/envs/PRO/clusters/sh%2F1/namespaces/risk%20rules')
  })
  it('describes gray rules in Chinese', () => {
    expect(grayText({ percent: 20, ips: [], labels: ['canary'] })).toBe('20% 的实例 或 标签 canary')
    expect(grayText({ percent: 0, ips: ['10.0.0.0/16'], labels: null as unknown as string[] })).toBe('IP 10.0.0.0/16')
  })
  it('formats times', () => {
    expect(timeAgo(new Date().toISOString())).toBe('刚刚')
    expect(timeAgo(new Date(Date.now() - 5 * 60_000).toISOString())).toBe('5 分钟前')
    expect(timeAgo(undefined)).toBe('—')
    expect(fmtTime('2026-12-18T10:15:00')).toBe('2026-12-18 10:15')
  })
  it('keeps validation issues on ApiError', () => {
    const e = new ApiError(400, 'bad', [{ path: 'server.port', message: '必须是整数' }])
    expect(e.status).toBe(400)
    expect(e.issues[0].path).toBe('server.port')
  })
  it('describes release windows and gates', () => {
    expect(windowText({ days: [1, 2, 3, 4, 5], start: '10:00', end: '18:00' })).toBe('工作日 10:00–18:00')
    expect(windowText({ days: [5], start: '22:00', end: '02:00' })).toBe('周五 22:00–次日 02:00')
    expect(windowText({ days: [1, 2, 3, 4, 5, 6, 7], start: '00:00', end: '24:00' })).toBe('每天 00:00–24:00')
    expect(gateText({ open: false, kind: 'freeze', message: '大促封版', canOverride: false })).toBe('大促封版。')
    const e = new ApiError(409, 'x', [], { open: false, canOverride: true })
    expect(e.gate?.canOverride).toBe(true)
  })
})
