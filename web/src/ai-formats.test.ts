import { describe, expect, it } from 'vitest'
import { isItemFormat } from './api'
import { foldContext, lineDiff } from './ui'
import { promptVars } from './pages/NamespacePanel'

describe('AI formats', () => {
  it('treats prompt like properties and model-route like a document', () => {
    expect(isItemFormat('prompt')).toBe(true)
    expect(isItemFormat('properties')).toBe(true)
    expect(isItemFormat('model-route')).toBe(false)
    expect(isItemFormat('json')).toBe(false)
  })
  it('lists prompt variables like the server', () => {
    expect(promptVars('你好 {{ name }}，订单 {{order.id}}，再见 {{name}}。{"a": {"b": 1}} {{1x}}')).toEqual(['name', 'order.id'])
  })
  it('diffs long text by line', () => {
    const d = lineDiff('a\nb\nc\nd', 'a\nB\nc\nd\ne')
    expect(d.filter(l => l.type !== 'same')).toEqual([
      { type: 'deleted', text: 'b' }, { type: 'added', text: 'B' }, { type: 'added', text: 'e' },
    ])
    expect(d.filter(l => l.type === 'same').map(l => l.text)).toEqual(['a', 'c', 'd'])
  })
  it('folds unchanged lines far from a change', () => {
    const old = Array.from({ length: 20 }, (_, i) => 'l' + i).join('\n')
    const now = old.replace('l10', 'L10')
    const f = foldContext(lineDiff(old, now))
    expect(f[0]).toBeNull()
    expect(f[f.length - 1]).toBeNull()
    expect(f.filter(Boolean).length).toBe(6)
  })
})
