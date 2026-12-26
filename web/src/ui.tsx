import { createContext, ReactNode, useCallback, useContext, useEffect, useState } from 'react'
import { toast as sonner } from 'sonner'
import {
  Activity, AppWindow, ArrowLeftRight, Gauge, Pause, Play, Square, Ban, Tag as TagIcon, Check, CircleAlert, Clock, Code, Copy, Download, Ellipsis, Eye, GitBranch, History, House, Inbox, KeyRound,
  LayoutGrid, List, Lock, LockOpen, LogOut, Pencil, Plus, RotateCcw, Rocket, ScrollText, Search, Server, Settings, ShieldAlert, ShieldCheck, Trash2, Undo2, Upload, UserCheck, Users, Webhook, X,
  type LucideIcon,
} from 'lucide-react'
import type { Change, Issue } from './api'
import { ApiError } from './api'
import { cn } from '@/lib/utils'
import { Badge, toneVariant } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Alert } from '@/components/ui/alert'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'

// ---------- icons (lucide, the shadcn/ui default set) ----------
const icons: Record<string, LucideIcon> = {
  home: House, apps: LayoutGrid, check: Check, compare: ArrowLeftRight, search: Search, log: ScrollText, users: Users,
  plus: Plus, x: X, edit: Pencil, trash: Trash2, lock: Lock, eye: Eye, rocket: Rocket, history: History, gray: GitBranch,
  server: Server, settings: Settings, undo: Undo2, key: KeyRound, hook: Webhook, logout: LogOut, code: Code, list: List,
  copy: Copy, clock: Clock, app: AppWindow, alert: CircleAlert, inbox: Inbox, unlock: LockOpen, shieldAlert: ShieldAlert,
  more: Ellipsis, ban: Ban, reset: RotateCcw, shield: ShieldCheck, enable: UserCheck, download: Download, upload: Upload,
  gauge: Gauge, pause: Pause, play: Play, stop: Square, activity: Activity, tag: TagIcon,
}
export function Icon({ name, size = 16, className }: { name: string; size?: number; className?: string }) {
  const C = icons[name] || CircleAlert
  return <C width={size} height={size} style={{ width: size, height: size }} strokeWidth={1.9} className={className} aria-hidden />
}

// ---------- toast (sonner) ----------
const ToastCtx = createContext<(msg: string, err?: boolean) => void>(() => {})
export function ToastProvider({ children }: { children: ReactNode }) {
  const push = useCallback((msg: string, err = false) => {
    if (err) sonner.error(msg, { duration: 5000 })
    else sonner.success(msg, { duration: 2600 })
  }, [])
  return <ToastCtx.Provider value={push}>{children}</ToastCtx.Provider>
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

// ---------- modal (shadcn Dialog) ----------
export function Modal({ title, description, onClose, children, footer, wide }: { title: ReactNode; description?: ReactNode; onClose: () => void; children: ReactNode; footer?: ReactNode; wide?: boolean }) {
  return (
    <Dialog open onOpenChange={o => { if (!o) onClose() }}>
      <DialogContent className={cn('flex max-h-[calc(100vh-3rem)] flex-col gap-0 p-0', wide ? 'max-w-3xl' : 'max-w-lg')} onOpenAutoFocus={e => {
        // let an autoFocus field inside the dialog win over the close button
        const el = (e.currentTarget as HTMLElement).querySelector<HTMLElement>('[autofocus],[data-autofocus]')
        if (el) { e.preventDefault(); el.focus() }
      }}>
        <DialogHeader className="px-6 pb-4 pr-12 pt-6">
          <DialogTitle className="text-base">{title}</DialogTitle>
          {description ? <DialogDescription>{description}</DialogDescription> : <DialogDescription className="sr-only">{typeof title === 'string' ? title : '对话框'}</DialogDescription>}
        </DialogHeader>
        <div className="min-h-0 flex-1 overflow-y-auto px-6 pb-6 text-sm">{children}</div>
        {footer && <DialogFooter className="border-t bg-muted/40 px-6 py-3 sm:rounded-b-xl">{footer}</DialogFooter>}
      </DialogContent>
    </Dialog>
  )
}

export function Confirm({ title, body, danger, okText = '确认', onOk, onClose }: { title: string; body: ReactNode; danger?: boolean; okText?: string; onOk: () => Promise<unknown> | void; onClose: () => void }) {
  const [busy, setBusy] = useState(false)
  return (
    <Modal title={title} onClose={onClose} footer={<>
      <Button variant="outline" onClick={onClose}>取消</Button>
      <Button variant={danger ? 'destructive' : 'default'} disabled={busy} onClick={async () => { setBusy(true); try { await onOk(); onClose() } catch { setBusy(false) } }}>{okText}</Button>
    </>}>
      <div className="leading-relaxed text-muted-foreground">{body}</div>
    </Modal>
  )
}

// ---------- page layout ----------
export function PageHeader({ title, description, icon, actions, className }: { title: ReactNode; description?: ReactNode; icon?: ReactNode; actions?: ReactNode; className?: string }) {
  return (
    <div className={cn('mb-6 flex flex-wrap items-center gap-4', className)}>
      {icon}
      <div className="min-w-0">
        <h1 className="text-2xl font-semibold tracking-tight">{title}</h1>
        {description && <div className="mt-1 text-sm text-muted-foreground">{description}</div>}
      </div>
      {actions && <div className="ml-auto flex flex-wrap items-center gap-2">{actions}</div>}
    </div>
  )
}

/** Wraps page content with the console's standard padding and width. */
export function Content({ children, className }: { children: ReactNode; className?: string }) {
  return <div className={cn('mx-auto w-full max-w-[1400px] px-6 pb-12 pt-6 lg:px-8', className)}>{children}</div>
}

/** A labelled form row: label on top, the control, then an optional hint. Renders a <label> so clicks focus the control. */
export function Field({ label, hint, children, className }: { label?: ReactNode; hint?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <label className={cn('mb-4 flex flex-col gap-2', className)}>
      {label && <span className="text-[13px] font-medium leading-none text-foreground/80">{label}</span>}
      {children}
      {hint && <span className="text-xs leading-relaxed text-muted-foreground">{hint}</span>}
    </label>
  )
}

/** Same layout as Field, but a <div>: for groups of buttons or several controls. */
export function FieldGroup({ label, hint, children, className }: { label?: ReactNode; hint?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <div className={cn('mb-4 flex flex-col gap-2', className)}>
      {label && <span className="text-[13px] font-medium leading-none text-foreground/80">{label}</span>}
      {children}
      {hint && <span className="text-xs leading-relaxed text-muted-foreground">{hint}</span>}
    </div>
  )
}

const bannerVariant = { red: 'destructive', amber: 'warning', blue: 'info', indigo: 'brand', green: 'success' } as const
const bannerIcon = { red: 'alert', amber: 'alert', blue: 'alert', indigo: 'gray', green: 'check' } as const
/** Inline status message (shadcn Alert). Children are the text; actions sit on the right. */
export function Banner({ tone, children, actions, className, icon = true }: { tone: keyof typeof bannerVariant; children: ReactNode; actions?: ReactNode; className?: string; icon?: boolean }) {
  return (
    <Alert variant={bannerVariant[tone]} className={cn('mb-4 items-center', className)}>
      {icon && <Icon name={bannerIcon[tone]} />}
      <div className="min-w-0 flex-1 leading-relaxed">{children}</div>
      {actions && <div className="ml-auto flex shrink-0 flex-wrap gap-2">{actions}</div>}
    </Alert>
  )
}

/** Badge with the console's tone names: '' / green / amber / red / blue / indigo. */
export function Tag({ tone, children, className, title }: { tone?: string; children: ReactNode; className?: string; title?: string }) {
  return <Badge variant={toneVariant(tone)} className={className} title={title}>{children}</Badge>
}

/** Segmented control (looks like a shadcn Tabs list, behaves like radio buttons). */
export function Segmented<T extends string | number>({ value, onChange, options, className, size = 'default' }: { value: T; onChange: (v: T) => void; options: readonly (readonly [T, ReactNode])[]; className?: string; size?: 'sm' | 'default' }) {
  return (
    <div role="radiogroup" className={cn('inline-flex items-center rounded-lg bg-muted p-1 text-muted-foreground', size === 'sm' ? 'h-8' : 'h-9', className)}>
      {options.map(([k, l]) => (
        <button key={String(k)} type="button" role="radio" aria-checked={value === k} onClick={() => onChange(k)}
          className={cn('inline-flex h-full items-center justify-center gap-1.5 whitespace-nowrap rounded-md px-3 text-sm font-medium transition-all hover:text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring',
            size === 'sm' && 'px-2.5 text-xs', value === k && 'bg-background text-foreground shadow')}>
          {l}
        </button>
      ))}
    </div>
  )
}

/** Definition list for detail views. */
export function KV({ items, className }: { items: ([ReactNode, ReactNode] | false | null | undefined)[]; className?: string }) {
  return (
    <dl className={cn('grid grid-cols-[7.5rem_1fr] gap-x-4 gap-y-2.5 text-sm', className)}>
      {items.filter(Boolean).map((it, i) => { const [k, v] = it as [ReactNode, ReactNode]; return <div key={i} className="contents"><dt className="text-muted-foreground">{k}</dt><dd className="m-0 min-w-0 break-words">{v}</dd></div> })}
    </dl>
  )
}

export function CodeBlock({ children, className }: { children: ReactNode; className?: string }) {
  return <pre className={cn('m-0 overflow-auto whitespace-pre rounded-lg border bg-zinc-950 px-4 py-3 font-mono text-[12.5px] leading-relaxed text-zinc-100 dark:bg-zinc-900/80', className)}>{children}</pre>
}

// ---------- misc ----------
export function Empty({ icon = 'inbox', title, children, className }: { icon?: string; title: string; children?: ReactNode; className?: string }) {
  // older callers passed an emoji; anything that isn't an icon name gets the inbox icon
  const name = icons[icon] ? icon : 'inbox'
  return (
    <div className={cn('flex flex-col items-center justify-center px-6 py-12 text-center', className)}>
      <div className="mb-3 flex size-11 items-center justify-center rounded-full border bg-muted/50 text-muted-foreground"><Icon name={name} size={20} /></div>
      <div className="font-medium">{title}</div>
      {children && <div className="mt-1.5 max-w-md text-sm leading-relaxed text-muted-foreground">{children}</div>}
    </div>
  )
}

export function Issues({ issues }: { issues: Issue[] }) {
  if (!issues.length) return null
  return (
    <Alert variant="destructive" className="mb-4 block">
      <ul className="m-0 list-disc space-y-1 pl-5">{issues.map((i, n) => <li key={n}>{i.path && <code className="rounded bg-background/60 px-1 font-mono text-xs">{i.path}</code>} {i.message}</li>)}</ul>
    </Alert>
  )
}

export type DiffLine = { type: 'same' | 'added' | 'deleted'; text: string }

/**
 * Line diff of two texts (longest common subsequence), for long values such
 * as prompts and documents. Inputs beyond a few thousand lines fall back to
 * "all old lines deleted, all new lines added" to keep the console fast.
 */
export function lineDiff(a: string, b: string): DiffLine[] {
  const x = a.split('\n'), y = b.split('\n')
  let start = 0
  while (start < x.length && start < y.length && x[start] === y[start]) start++
  let ex = x.length, ey = y.length
  while (ex > start && ey > start && x[ex - 1] === y[ey - 1]) { ex--; ey-- }
  const mx = x.slice(start, ex), my = y.slice(start, ey)
  const mid: DiffLine[] = []
  if (mx.length * my.length > 4_000_000) {
    mx.forEach(t => mid.push({ type: 'deleted', text: t }))
    my.forEach(t => mid.push({ type: 'added', text: t }))
  } else {
    const n = mx.length, m = my.length
    const dp = Array.from({ length: n + 1 }, () => new Uint32Array(m + 1))
    for (let i = n - 1; i >= 0; i--) for (let j = m - 1; j >= 0; j--) dp[i][j] = mx[i] === my[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1])
    let i = 0, j = 0
    while (i < n || j < m) {
      if (i < n && j < m && mx[i] === my[j]) { mid.push({ type: 'same', text: mx[i] }); i++; j++ }
      else if (i < n && (j === m || dp[i + 1][j] >= dp[i][j + 1])) { mid.push({ type: 'deleted', text: mx[i] }); i++ }
      else { mid.push({ type: 'added', text: my[j] }); j++ }
    }
  }
  return [...x.slice(0, start).map(t => ({ type: 'same' as const, text: t })), ...mid, ...x.slice(ex).map(t => ({ type: 'same' as const, text: t }))]
}

/** Collapses unchanged runs longer than 2×context lines into a marker (null). */
export function foldContext(lines: DiffLine[], context = 2): (DiffLine | null)[] {
  const keep = lines.map(() => false)
  lines.forEach((l, i) => { if (l.type !== 'same') for (let k = Math.max(0, i - context); k <= Math.min(lines.length - 1, i + context); k++) keep[k] = true })
  const out: (DiffLine | null)[] = []
  lines.forEach((l, i) => { if (keep[i]) out.push(l); else if (out[out.length - 1] !== null) out.push(null) })
  return out
}

function LineDiff({ old, now }: { old: string; now: string }) {
  const lines = foldContext(lineDiff(old, now))
  return (
    <div className="-mx-1">
      {lines.map((l, i) => l === null
        ? <div key={i} className="px-1 text-muted-foreground/70">⋯</div>
        : <div key={i} className={cn('px-1', l.type === 'added' && 'bg-emerald-100/70 text-emerald-800 dark:bg-emerald-900/40 dark:text-emerald-300', l.type === 'deleted' && 'bg-red-100/70 text-red-700 line-through decoration-red-400/60 dark:bg-red-900/40 dark:text-red-300')}>
          <span className="mr-2 select-none text-muted-foreground/70">{l.type === 'added' ? '+' : l.type === 'deleted' ? '−' : ' '}</span>{l.text || ' '}
        </div>)}
    </div>
  )
}

export function DiffView({ changes, emptyText = '没有差异' }: { changes: Change[]; emptyText?: string }) {
  if (!changes.length) return <div className="py-3 text-sm text-muted-foreground">{emptyText}</div>
  const sig = { added: '+', deleted: '−', modified: '~' }
  const tone = {
    added: 'bg-emerald-50/70 dark:bg-emerald-950/30 [&_.sig]:text-emerald-600 dark:[&_.sig]:text-emerald-400',
    deleted: 'bg-red-50/70 dark:bg-red-950/30 [&_.sig]:text-red-600 dark:[&_.sig]:text-red-400',
    modified: 'bg-amber-50/70 dark:bg-amber-950/30 [&_.sig]:text-amber-600 dark:[&_.sig]:text-amber-400',
  }
  return (
    <div className="overflow-hidden rounded-lg border font-mono text-[12.5px]">
      {changes.map(c => (
        <div key={c.key} className={cn('grid grid-cols-[1.75rem_minmax(140px,32%)_1fr] border-b last:border-b-0', tone[c.type])}>
          <div className="sig py-2 text-center font-bold">{sig[c.type]}</div>
          <div className="break-all py-2 pr-3 font-semibold">{c.key}{c.secret && <span title="加密配置"><Icon name="lock" size={12} className="ml-1 inline text-muted-foreground" /></span>}</div>
          <div className="whitespace-pre-wrap break-all py-2 pr-3">
            {c.type === 'modified' && !c.secret && ((c.old || '').includes('\n') || (c.new || '').includes('\n')) ? <LineDiff old={c.old || ''} now={c.new || ''} />
              : c.type === 'modified' ? <><del className="text-red-600/80 dark:text-red-400/80">{c.old}</del>{'\n'}<ins className="text-emerald-700 no-underline dark:text-emerald-400">{c.new}</ins></>
              : c.type === 'added' ? <ins className="text-emerald-700 no-underline dark:text-emerald-400">{c.new}</ins> : <del className="text-red-600/80 dark:text-red-400/80">{c.old}</del>}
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

const palette = [
  'from-violet-500 to-indigo-600', 'from-sky-500 to-cyan-600', 'from-emerald-500 to-teal-600', 'from-amber-500 to-orange-600',
  'from-pink-500 to-rose-600', 'from-fuchsia-500 to-purple-600', 'from-blue-500 to-indigo-600', 'from-red-500 to-rose-600',
]
export function AppIcon({ id, size = 36, className }: { id: string; size?: number; className?: string }) {
  let h = 0
  for (const c of id) h = (h * 31 + c.charCodeAt(0)) >>> 0
  return (
    <div className={cn('grid shrink-0 place-items-center rounded-lg bg-gradient-to-br font-semibold text-white shadow-sm', palette[h % palette.length], className)}
      style={{ width: size, height: size, fontSize: Math.round(size * 0.42) }}>
      {id.slice(0, 1).toUpperCase()}
    </div>
  )
}

export function Avatar({ name, className }: { name: string; className?: string }) {
  return <div className={cn('grid size-8 shrink-0 place-items-center rounded-full bg-muted text-xs font-semibold text-muted-foreground ring-1 ring-border', className)}>{name.slice(0, 1).toUpperCase()}</div>
}

export function copy(text: string, toast: (m: string) => void) {
  navigator.clipboard?.writeText(text).then(() => toast('已复制'), () => toast('复制失败，请手动选择'))
}

// Brand mark: a stylised pineapple (大菠萝).
export function Logo({ size = 30 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 32 32" aria-label="Dbollo">
      <rect width="32" height="32" rx="8" className="fill-zinc-900 dark:fill-zinc-800" />
      <path d="M16 4.5c-1.2 2-1.4 4-0.6 6.2M16 10.7c-2.4-2.2-5-2.6-7-1.8 1.8.4 4.2 1.4 7 3.4M16 10.7c2.4-2.2 5-2.6 7-1.8-1.8.4-4.2 1.4-7 3.4" stroke="#4ade80" strokeWidth="2.2" strokeLinecap="round" fill="none" />
      <ellipse cx="16" cy="20" rx="7" ry="8" fill="#fbbf24" />
      <path d="M11 15.5l9 9M13.5 13l8 8M10 20l5.5 5.5M20 15.5l-9 9M18.5 13l-8 8M22 20l-5.5 5.5" stroke="#b45309" strokeWidth="1.1" strokeLinecap="round" opacity=".55" />
    </svg>
  )
}
