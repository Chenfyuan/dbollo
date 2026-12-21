import { useEffect, useState } from 'react'
import { useLocation } from 'react-router-dom'
import { ApiError, AuthMethods, AuthProvider, get, Me, post } from '../api'
import { Banner, Field, Icon, Logo, Segmented } from '../ui'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

const features = [
  'SSE 实时推送，无需数据库轮询',
  '按比例 / IP / 标签灰度，一键全量或撤销',
  'JSON Schema 校验，坏配置发不出去',
  '敏感配置加密存储，发布可要求双人审批',
  '任意版本回滚、环境对比与同步',
]

// LOCAL is the Dbollo password form, next to the LDAP forms.
export const LOCAL = '__local'

/** The sign-in methods the login page shows, from /api/auth/methods. */
export function loginLayout(m: AuthMethods | null, showAdmin: boolean) {
  const providers = m?.providers ?? []
  const redirect = providers.filter(p => p.redirect)
  const forms: { id: string; name: string }[] = providers.filter(p => !p.redirect).map(p => ({ id: p.id, name: p.name }))
  const mode = m?.passwordLogin ?? 'all'
  // with single sign-on and passwords for admins only, the password form
  // hides behind a link: it is the emergency way in, not the front door
  const localHidden = mode === 'off' || (mode === 'admins' && providers.length > 0 && !showAdmin)
  if (!localHidden) forms.push({ id: LOCAL, name: mode === 'admins' ? '管理员账号' : 'Dbollo 账号' })
  return { redirect, forms, adminLink: mode === 'admins' && providers.length > 0 && !showAdmin, mode }
}

export default function Login({ onLogin }: { onLogin: (m: Me) => void }) {
  const loc = useLocation()
  const params = new URLSearchParams(loc.search)
  const next = params.get('next') || '/'
  const [methods, setMethods] = useState<AuthMethods | null>(null)
  const [showAdmin, setShowAdmin] = useState(false)
  const [form, setForm] = useState('')
  const [username, setU] = useState('')
  const [password, setP] = useState('')
  const [err, setErr] = useState(params.get('sso_error') || '')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    get<AuthMethods>('/api/auth/methods').then(setMethods).catch(() => setMethods({ passwordLogin: 'all', providers: [] }))
    // don't leave the error in the address bar for a reload to show again
    if (params.get('sso_error')) window.history.replaceState(null, '', '/login' + (params.get('next') ? '?next=' + encodeURIComponent(next) : ''))
  }, [])

  const layout = loginLayout(methods, showAdmin)
  const active = layout.forms.find(f => f.id === form) ?? layout.forms[0]
  const isLocal = active?.id === LOCAL

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!active) return
    setBusy(true); setErr('')
    try {
      const url = isLocal ? '/api/login' : `/api/auth/${encodeURIComponent(active.id)}/login`
      onLogin(await post<Me>(url, { username, password }))
    } catch (e) { setErr(e instanceof ApiError ? e.message : '登录失败') } finally { setBusy(false) }
  }

  return (
    <div className="grid min-h-screen lg:grid-cols-[1.05fr_1fr]">
      <div className="relative hidden flex-col justify-between overflow-hidden bg-zinc-950 p-12 text-zinc-100 lg:flex">
        <div aria-hidden className="pointer-events-none absolute inset-0 bg-[radial-gradient(ellipse_at_top_left,rgba(251,191,36,0.14),transparent_55%),radial-gradient(ellipse_at_bottom_right,rgba(74,222,128,0.10),transparent_50%)]" />
        <div aria-hidden className="pointer-events-none absolute inset-0 opacity-[0.07] [background-image:linear-gradient(to_right,#fff_1px,transparent_1px),linear-gradient(to_bottom,#fff_1px,transparent_1px)] [background-size:48px_48px] [mask-image:radial-gradient(ellipse_at_center,black,transparent_75%)]" />
        <div className="relative flex items-center gap-3">
          <Logo size={34} />
          <div className="leading-tight"><div className="text-lg font-semibold">Dbollo</div><div className="text-sm text-zinc-400">大菠萝配置中心</div></div>
        </div>
        <div className="relative">
          <h1 className="text-4xl font-semibold leading-tight tracking-tight text-white">配置改动，<br />毫秒级送达每一个实例。</h1>
          <ul className="mt-8 grid gap-3.5 text-[15px] text-zinc-300">
            {features.map(f => (
              <li key={f} className="flex items-center gap-3">
                <span className="grid size-5 shrink-0 place-items-center rounded-full bg-white/10 text-amber-300 ring-1 ring-white/15"><Icon name="check" size={12} /></span>{f}
              </li>
            ))}
          </ul>
        </div>
        <div className="relative text-sm text-zinc-500">单个二进制，零外部依赖即可运行</div>
      </div>
      <div className="flex items-center justify-center p-6 sm:p-10">
        <div className="w-full max-w-sm">
          <div className="mb-8 flex items-center gap-2.5 lg:hidden"><Logo size={30} /><span className="font-semibold">Dbollo</span><span className="text-sm text-muted-foreground">大菠萝配置中心</span></div>
          <h1 className="text-2xl font-semibold tracking-tight">登录</h1>
          <p className="mb-8 mt-1.5 text-sm text-muted-foreground">{methods?.providers.length ? '使用公司账号进入控制台' : '使用你的 Dbollo 账号进入控制台'}</p>
          {methods === null ? <div className="h-40" /> : <>
            {layout.redirect.length > 0 && (
              <div className="grid gap-2.5">
                {layout.redirect.map(p => <SSOButton key={p.id} p={p} next={next} />)}
              </div>
            )}
            {layout.redirect.length > 0 && layout.forms.length > 0 && (
              <div className="my-6 flex items-center gap-3 text-xs text-muted-foreground"><span className="h-px flex-1 bg-border" />或用账号密码登录<span className="h-px flex-1 bg-border" /></div>
            )}
            {err && !active && <Banner tone="red" className="mt-4">{err}</Banner>}
            {active && (
              <form onSubmit={submit}>
                {layout.forms.length > 1 && (
                  <Segmented className="mb-5 flex w-full [&>*]:flex-1" value={active.id} onChange={v => { setForm(v); setErr('') }}
                    options={layout.forms.map(f => [f.id, f.name] as const)} />
                )}
                <Field label="用户名"><Input autoFocus={layout.redirect.length === 0} value={username} onChange={e => setU(e.target.value)} autoComplete="username" /></Field>
                <Field label="密码"><Input type="password" value={password} onChange={e => setP(e.target.value)} autoComplete="current-password" /></Field>
                {err && <Banner tone="red">{err}</Banner>}
                <Button className="mt-2 h-10 w-full" variant={layout.redirect.length ? 'outline' : 'default'} disabled={busy || !username || !password}>
                  {busy ? '登录中…' : isLocal || layout.forms.length > 1 ? '登录' : `用 ${active.name} 登录`}
                </Button>
              </form>
            )}
            {layout.adminLink && (
              <button type="button" className="mt-6 text-xs text-muted-foreground underline-offset-4 hover:text-foreground hover:underline" onClick={() => { setShowAdmin(true); setForm(LOCAL); setErr('') }}>
                管理员用 Dbollo 密码登录
              </button>
            )}
            {layout.mode === 'all' && !methods.providers.length && (
              <p className="mt-6 text-xs leading-relaxed text-muted-foreground">首次启动时，管理员 admin 的一次性密码会打印在服务日志里，也可以用环境变量 DBOLLO_ADMIN_PASSWORD 事先指定。忘记密码可以请管理员重置。</p>
            )}
          </>}
        </div>
      </div>
    </div>
  )
}

function SSOButton({ p, next }: { p: AuthProvider; next: string }) {
  const [going, setGoing] = useState(false)
  return (
    <Button asChild className="h-10 w-full" onClick={() => setGoing(true)}>
      <a href={`/api/auth/${encodeURIComponent(p.id)}/login?next=${encodeURIComponent(next)}`}>
        <Icon name="key" />{going ? '正在跳转…' : `使用 ${p.name} 登录`}
      </a>
    </Button>
  )
}
