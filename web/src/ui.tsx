import { createContext, ReactNode, useCallback, useContext, useEffect, useRef, useState } from 'react'
import type { Change, Issue } from './api'
import { ApiError } from './api'

// ---------- icons (inline, stroke style) ----------
const paths: Record<string, string> = {
  home: 'M3 10.5 12 3l9 7.5V21h-6v-6H9v6H3z',
  apps: 'M4 4h7v7H4zM13 4h7v7h-7zM4 13h7v7H4zM13 13h7v7h-7z',
  check: 'M5 12.5 10 17 19 7',
  compare: 'M8 3v18M16 3v18M3 8h5M16 16h5',
  search: 'M11 4a7 7 0 1 0 0 14 7 7 0 0 0 0-14zM20 20l-4-4',
  log: 'M8 6h12M8 12h12M8 18h12M4 6h.01M4 12h.01M4 18h.01',
  users: 'M16 19v-1a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v1M9 10a3 3 0 1 0 0-6 3 3 0 0 0 0 6zM22 19v-1a4 4 0 0 0-3-3.9M16 4.1a3 3 0 0 1 0 5.8',
  plus: 'M12 5v14M5 12h14',
  x: 'M6 6l12 12M18 6 6 18',
  edit: 'M4 20h4L19 9l-4-4L4 16z',
  trash: 'M4 7h16M9 7V4h6v3M6 7l1 13h10l1-13',
  lock: 'M6 11h12v9H6zM8 11V8a4 4 0 0 1 8 0v3',
  eye: 'M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12zM12 9a3 3 0 1 0 0 6 3 3 0 0 0 0-6z',
  rocket: 'M5 15c-1.5 1.5-2 4-2 6 2 0 4.5-.5 6-2M14 4c3 0 6 3 6 6l-7 7-6-6zM15 9h.01',
  history: 'M3 12a9 9 0 1 0 3-6.7L3 8M3 3v5h5M12 7v5l3 2',
  gray: 'M12 3v18M12 3a9 9 0 0 1 0 18',
  server: 'M4 4h16v6H4zM4 14h16v6H4zM8 7h.01M8 17h.01',
  settings: 'M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6zM19.4 15a1.7 1.7 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.7 1.7 0 0 0-2.9 1.2V21a2 2 0 1 1-4 0v-.1a1.7 1.7 0 0 0-2.9-1.2l-.1.1a2 2 0 1 1-2.8-2.8l.1-.1A1.7 1.7 0 0 0 3 15H3a2 2 0 1 1 0-4h.1a1.7 1.7 0 0 0 1.2-2.9l-.1-.1a2 2 0 1 1 2.8-2.8l.1.1A1.7 1.7 0 0 0 9 4.6V4.5a2 2 0 1 1 4 0v.1a1.7 1.7 0 0 0 2.9 1.2l.1-.1a2 2 0 1 1 2.8 2.8l-.1.1a1.7 1.7 0 0 0 1.2 2.9h.1a2 2 0 1 1 0 4h-.1a1.7 1.7 0 0 0-1.5 1z',
  undo: 'M9 14 4 9l5-5M4 9h11a5 5 0 0 1 0 10h-3',
  key: 'M15 7a4 4 0 1 1-3.5 6L4 20v-3h2v-2h2l2.5-2.5A4 4 0 0 1 15 7z',
  hook: 'M18 16a3 3 0 1 1-2.8 4M6 16a3 3 0 1 0 2.8 4M12 4a3 3 0 0 0-1.5 5.6L6 16M14 9.5l4 6.5M9 20h6',
  logout: 'M15 4h4v16h-4M10 8l-4 4 4 4M6 12h10',
  code: 'M8 8l-4 4 4 4M16 8l4 4-4 4',
  list: 'M4 6h16M4 12h16M4 18h16',
  copy: 'M9 9h11v11H9zM5 15V4h11',
}
export function Icon({ name, size = 16 }: { name: string; size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={1.8} strokeLinecap="round" strokeLinejoin="round" aria-hidden>
      <path d={paths[name] || ''} />
    </svg>
  )
}

// ---------- toast ----------
type Toast = { id: number; msg: string; err?: boolean }
const ToastCtx = createContext<(msg: string, err?: boolean) => void>(() => {})
export function ToastProvider({ children }: { children: ReactNode }) {
  const [list, setList] = useState<Toast[]>([])
  const seq = useRef(0)
  const push = useCallback((msg: string, err = false) => {
    const id = ++seq.current
    setList(l => [...l, { id, msg, err }])
    setTimeout(() => setList(l => l.filter(t => t.id !== id)), err ? 5000 : 2600)
  }, [])
  return (
    <ToastCtx.Provider value={push}>
      {children}
      <div className="toasts">{list.map(t => <div key={t.id} className={'toast' + (t.err ? ' err' : '')}>{t.err ? '⚠' : '✓'} {t.msg}</div>)}</div>
    </ToastCtx.Provider>
  )
}
export const useToast = () => useContext(ToastCtx)

/** Wraps an async action: shows a toast on error, optional success message. */
export function useAction() {
  const toast = useToast()
  const [busy, setBusy] = useState(false)
  const run = useCallback(async <T,>(fn: () => Promise<T>, ok?: string): Promise<T | undefined> => {
    setBusy(true)
    try {
      const r = await fn()
      if (ok) toast(ok)
      return r
    } catch (e) {
      if (!(e instanceof ApiError && e.issues.length)) toast(e instanceof Error ? e.message : String(e), true)
      throw e
    } finally { setBusy(false) }
  }, [toast])
  return { busy, run }
}

// ---------- data loading ----------
export function useLoad<T>(fn: () => Promise<T>, deps: unknown[]) {
  const [data, setData] = useState<T | null>(null)
  const [error, setError] = useState<string>('')
  const [tick, setTick] = useState(0)
  useEffect(() => {
    let live = true
    fn().then(d => { if (live) { setData(d); setError('') } }).catch(e => live && setError(e.message))
    return () => { live = false }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, tick])
  return { data, error, reload: () => setTick(t => t + 1), setData }
}

// ---------- modal ----------
export function Modal({ title, onClose, children, footer, wide }: { title: ReactNode; onClose: () => void; children: ReactNode; footer?: ReactNode; wide?: boolean }) {
  useEffect(() => {
    const h = (e: KeyboardEvent) => e.key === 'Escape' && onClose()
    window.addEventListener('keydown', h)
    return () => window.removeEventListener('keydown', h)
  }, [onClose])
  return (
    <div className="overlay" onMouseDown={e => e.target === e.currentTarget && onClose()}>
      <div className={'modal' + (wide ? ' wide' : '')} role="dialog">
        <div className="modal-h"><h2>{title}</h2><button className="btn ghost icon x" onClick={onClose} aria-label="关闭"><Icon name="x" /></button></div>
        <div className="modal-b">{children}</div>
        {footer && <div className="modal-f">{footer}</div>}
      </div>
    </div>
  )
}

export function Confirm({ title, body, danger, okText = '确认', onOk, onClose }: { title: string; body: ReactNode; danger?: boolean; okText?: string; onOk: () => Promise<unknown> | void; onClose: () => void }) {
  const [busy, setBusy] = useState(false)
  return (
    <Modal title={title} onClose={onClose} footer={<>
      <button className="btn" onClick={onClose}>取消</button>
      <button className={'btn ' + (danger ? 'danger solid' : 'primary')} disabled={busy} onClick={async () => { setBusy(true); try { await onOk(); onClose() } catch { setBusy(false) } }}>{okText}</button>
    </>}>
      <div className="muted">{body}</div>
    </Modal>
  )
}

// ---------- misc ----------
export function Empty({ icon = '📭', title, children }: { icon?: string; title: string; children?: ReactNode }) {
  return <div className="empty"><div className="ico">{icon}</div><div style={{ fontWeight: 600, color: 'var(--text)' }}>{title}</div>{children && <div style={{ marginTop: 6 }}>{children}</div>}</div>
}

export function Issues({ issues }: { issues: Issue[] }) {
  if (!issues.length) return null
  return <ul className="issues">{issues.map((i, n) => <li key={n}>{i.path && <code>{i.path}</code>} {i.message}</li>)}</ul>
}

export function DiffView({ changes, emptyText = '没有差异' }: { changes: Change[]; emptyText?: string }) {
  if (!changes.length) return <div className="faint" style={{ padding: '12px 0' }}>{emptyText}</div>
  const sig = { added: '+', deleted: '−', modified: '~' }
  return (
    <div className="diff">
      {changes.map(c => (
        <div key={c.key} className={'d ' + c.type}>
          <div className="sig">{sig[c.type]}</div>
          <div className="k">{c.key}{c.secret && <span title="加密配置"> 🔒</span>}</div>
          <div>
            {c.type === 'modified' ? <><del>{c.old}</del>{'\n'}<ins>{c.new}</ins></> : c.type === 'added' ? <ins>{c.new}</ins> : <del>{c.old}</del>}
          </div>
        </div>
      ))}
    </div>
  )
}

export function timeAgo(ts?: string) {
  if (!ts) return '—'
  const d = new Date(ts).getTime()
  const s = Math.round((Date.now() - d) / 1000)
  if (s < 45) return '刚刚'
  if (s < 3600) return `${Math.round(s / 60)} 分钟前`
  if (s < 86400) return `${Math.round(s / 3600)} 小时前`
  if (s < 86400 * 7) return `${Math.round(s / 86400)} 天前`
  return fmtTime(ts)
}
export function fmtTime(ts?: string) {
  if (!ts) return '—'
  const d = new Date(ts)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

export const roleName: Record<string, string> = { owner: '负责人', editor: '编辑者', viewer: '只读', admin: '管理员' }
export const kindName: Record<string, [string, string]> = {
  publish: ['发布', 'indigo'], gray: ['灰度', 'amber'], rollback: ['回滚', 'red'], promote: ['灰度转全量', 'green'],
}
export const statusName: Record<string, [string, string]> = {
  open: ['待审批', 'amber'], approved: ['已通过', 'green'], rejected: ['已驳回', 'red'], closed: ['已撤回', ''], stale: ['已过期', ''],
}

const palette = ['#4f46e5', '#0891b2', '#059669', '#d97706', '#db2777', '#7c3aed', '#2563eb', '#dc2626']
export function AppIcon({ id, size = 36 }: { id: string; size?: number }) {
  let h = 0
  for (const c of id) h = (h * 31 + c.charCodeAt(0)) >>> 0
  return <div className="app-icon" style={{ background: palette[h % palette.length], width: size, height: size }}>{id.slice(0, 1).toUpperCase()}</div>
}

export function copy(text: string, toast: (m: string) => void) {
  navigator.clipboard?.writeText(text).then(() => toast('已复制'), () => toast('复制失败，请手动选择'))
}

// Brand mark: a stylised pineapple (大菠萝).
export function Logo({ size = 30 }: { size?: number }) {
  return <svg width={size} height={size} viewBox="0 0 32 32" aria-label="Dbollo"><rect width="32" height="32" rx="8" fill="#4f46e5"/><path d="M16 4.5c-1.2 2-1.4 4-0.6 6.2M16 10.7c-2.4-2.2-5-2.6-7-1.8 1.8.4 4.2 1.4 7 3.4M16 10.7c2.4-2.2 5-2.6 7-1.8-1.8.4-4.2 1.4-7 3.4" stroke="#4ade80" strokeWidth="2.2" strokeLinecap="round" fill="none"/><ellipse cx="16" cy="20" rx="7" ry="8" fill="#fbbf24"/><path d="M11 15.5l9 9M13.5 13l8 8M10 20l5.5 5.5M20 15.5l-9 9M18.5 13l-8 8M22 20l-5.5 5.5" stroke="#b45309" strokeWidth="1.1" strokeLinecap="round" opacity=".55"/></svg>
}
