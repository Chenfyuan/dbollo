import { describe, expect, it } from 'vitest'
import { passwordProblems } from './pages/Account'
import { userStatus } from './pages/Users'
import { effectiveEnvRole } from './pages/AppSettings'

describe('weak passwords', () => {
  it('refuses the old default and other common ones, like the server', () => {
    for (const pw of ['admin123', 'ADMIN123', '12345678', 'password']) {
      expect(passwordProblems({ old: 'x', next: pw, confirm: pw }, 'alice')).toContain('这个密码太常见了，请换一个')
    }
    expect(passwordProblems({ old: 'x', next: 'n3w-passw0rd', confirm: 'n3w-passw0rd' }, 'alice')).toEqual([])
  })
})

describe('account status', () => {
  const base = { username: 'a', display: '', admin: false, createdAt: '' }
  it('shows the most important state first', () => {
    expect(userStatus(base)).toEqual([['正常', 'green']])
    expect(userStatus({ ...base, disabled: true, locked: true }).map(x => x[0])).toEqual(['已停用', '已锁定'])
    expect(userStatus({ ...base, mustChangePassword: true })[0][0]).toBe('待改密码')
  })
})

describe('environment roles', () => {
  const DEV = { name: 'DEV', description: '', protected: false }
  const PRO = { name: 'PRO', description: '', protected: true }
  it('caps editors on protected environments', () => {
    const m = { role: 'editor', envRoles: {} }
    expect(effectiveEnvRole(m, DEV)).toBe('editor')
    expect(effectiveEnvRole(m, PRO)).toBe('viewer')
  })
  it('lets a grant replace the app role', () => {
    expect(effectiveEnvRole({ role: 'editor', envRoles: { PRO: 'editor' } }, PRO)).toBe('editor')
    expect(effectiveEnvRole({ role: 'editor', envRoles: { DEV: 'viewer' } }, DEV)).toBe('viewer')
    expect(effectiveEnvRole({ role: 'viewer', envRoles: { DEV: 'editor' } }, DEV)).toBe('editor')
  })
  it('keeps owners in charge everywhere', () => {
    expect(effectiveEnvRole({ role: 'owner', envRoles: {} }, PRO)).toBe('owner')
  })
})
