import { describe, expect, it } from 'vitest'
import { LOCAL, loginLayout } from './pages/Login'
import type { AuthMethods } from './api'

const corp = { id: 'corp', type: 'oidc', name: '公司账号', redirect: true } as const
const ad = { id: 'ad', type: 'ldap', name: '域账号', redirect: false } as const

describe('loginLayout', () => {
  it('shows only the password form without single sign-on', () => {
    const l = loginLayout({ passwordLogin: 'all', providers: [] }, false)
    expect(l.redirect).toEqual([])
    expect(l.forms.map(f => f.id)).toEqual([LOCAL])
    expect(l.adminLink).toBe(false)
  })
  it('puts LDAP next to the Dbollo password when everyone may use passwords', () => {
    const l = loginLayout({ passwordLogin: 'all', providers: [corp, ad] }, false)
    expect(l.redirect.map(p => p.id)).toEqual(['corp'])
    expect(l.forms.map(f => f.id)).toEqual(['ad', LOCAL])
  })
  it('hides the password form behind a link when only admins may use it', () => {
    const m: AuthMethods = { passwordLogin: 'admins', providers: [corp] }
    expect(loginLayout(m, false).forms).toEqual([])
    expect(loginLayout(m, false).adminLink).toBe(true)
    const shown = loginLayout(m, true)
    expect(shown.forms.map(f => f.name)).toEqual(['管理员账号'])
    expect(shown.adminLink).toBe(false)
  })
  it('offers no password form when it is off', () => {
    const l = loginLayout({ passwordLogin: 'off', providers: [ad] }, true)
    expect(l.forms.map(f => f.id)).toEqual(['ad'])
    expect(l.adminLink).toBe(false)
  })
})
