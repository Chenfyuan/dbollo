import { describe, expect, it } from 'vitest'
import { exportFileName, keyDelta, parseBundle, summarize } from './backup'

const file = {
  format: 'dbollo-export', version: 1, exportedAt: '2026-12-23T02:03:04.5Z', exportedBy: 'admin', drafts: true,
  secrets: { mode: 'encrypted', count: 1 },
  envs: [{ name: 'DEV', description: '', protected: false }],
  apps: [{
    id: 'order', name: '订单', description: '', clientAuthMode: 'enforce', members: [], namespaces: [],
    envs: [{ name: 'DEV', clusters: [{ name: 'default', namespaces: [
      { namespace: 'application', release: { version: 3, title: '', createdAt: '', items: [{ key: 'a', value: '1' }, { key: 'b', secret: true, enc: 'x' }] }, draft: [{ key: 'a', value: '2' }] },
    ] }] }],
  }],
}

describe('export files', () => {
  it('reads an export and counts it', () => {
    const b = parseBundle(JSON.stringify(file))
    expect(summarize(b)).toEqual({ apps: 1, envs: 1, configs: 1, drafts: 1, keys: 2, secrets: 1 })
    expect(exportFileName(b)).toBe('dbollo-export-order-20261223-020304.json')
  })
  it('refuses other files', () => {
    expect(() => parseBundle('not json')).toThrow('不是 JSON')
    expect(() => parseBundle('{"format":"x"}')).toThrow('不是 Dbollo')
    expect(() => parseBundle(JSON.stringify({ ...file, version: 9 }))).toThrow('请先升级')
  })
  it('sums key changes', () => {
    expect(keyDelta({ kind: 'config', target: 'x', action: 'update', added: ['a'], changed: [], removed: ['b', 'c'] })).toBe('+1 ~0 -2')
    expect(keyDelta({ kind: 'app', target: 'x', action: 'create' })).toBe('')
  })
})
