import { describe, expect, it } from 'vitest'
import { passwordProblems } from './pages/Account'
import { attemptsText, deliveryQuery, eventText, lastStatusBadge } from './pages/WebhookDeliveries'

describe('change password form', () => {
  const ok = { old: 'admin123', next: 'n3w-passw0rd', confirm: 'n3w-passw0rd' }
  it('accepts a good password', () => {
    expect(passwordProblems(ok, 'alice')).toEqual([])
    expect(passwordProblems({ old: 'x', next: '密码密码密码密码', confirm: '密码密码密码密码' }, 'alice')).toEqual([])
  })
  it('mirrors the server rules', () => {
    expect(passwordProblems({ ...ok, old: '' }, 'alice')).toContain('请输入当前密码')
    expect(passwordProblems({ old: 'x', next: '', confirm: '' }, 'alice')).toEqual(['请输入新密码'])
    expect(passwordProblems({ old: 'x', next: 'short', confirm: 'short' }, 'alice')).toEqual(['新密码至少 8 位'])
    expect(passwordProblems({ old: 'x', next: 'Alice1234', confirm: 'Alice1234' }, 'alice1234')).toEqual(['新密码不能和用户名相同'])
    expect(passwordProblems({ old: 'x', next: ' spaced-out ', confirm: ' spaced-out ' }, 'alice')).toEqual(['新密码首尾不能有空格'])
    expect(passwordProblems({ old: 'same-pass', next: 'same-pass', confirm: 'same-pass' }, 'alice')).toEqual(['新密码不能和当前密码相同'])
    expect(passwordProblems({ ...ok, confirm: 'other' }, 'alice')).toEqual(['两次输入的新密码不一致'])
    const long = '密'.repeat(25) // 75 bytes
    expect(passwordProblems({ old: 'x', next: long, confirm: long }, 'alice')[0]).toMatch('最多 72 个字节')
  })
})

describe('webhook deliveries', () => {
  it('builds the list query', () => {
    expect(deliveryQuery({ status: '', hook: 0, event: '' })).toBe('?limit=50')
    expect(deliveryQuery({ status: 'failed', hook: 3, event: 'release.publish' }, 120))
      .toBe('?limit=50&status=failed&hook=3&event=release.publish&before=120')
  })
  it('shortens a hook last status', () => {
    expect(lastStatusBadge('')).toBeNull()
    expect(lastStatusBadge('204 @ 2026-12-18T10:00:00Z')).toEqual({ text: 'HTTP 204', tone: 'green' })
    expect(lastStatusBadge('502 @ 2026-12-18T10:00:00Z | upstream robot quota exceeded')).toEqual({ text: 'HTTP 502', tone: 'red' })
    expect(lastStatusBadge('error: dial tcp: connection refused')).toEqual({ text: '请求失败', tone: 'red' })
    expect(lastStatusBadge('hook disabled')).toEqual({ text: '已停用', tone: '' })
  })
  it('describes attempts', () => {
    expect(attemptsText({ status: 'pending', attempts: 0, maxAttempts: 7 })).toBe('排队中，马上投递')
    expect(attemptsText({ status: 'pending', attempts: 2, maxAttempts: 7, nextAt: 'x' })).toBe('已试 2 次，还会自动重试')
    expect(attemptsText({ status: 'sent', attempts: 1, maxAttempts: 7 })).toBe('一次成功')
    expect(attemptsText({ status: 'sent', attempts: 3, maxAttempts: 7 })).toBe('第 3 次成功')
    expect(attemptsText({ status: 'failed', attempts: 7, maxAttempts: 7 })).toBe('7 次都失败了，不再自动重试')
    expect(eventText('release.rollback')).toBe('回滚')
    expect(eventText('release.something-new')).toBe('release.something-new')
  })
})
