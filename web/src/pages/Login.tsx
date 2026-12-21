import { useState } from 'react'
import { ApiError, Me, post } from '../api'
import { Banner, Field, Icon, Logo } from '../ui'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

const features = [
  'SSE 实时推送，无需数据库轮询',
  '按比例 / IP / 标签灰度，一键全量或撤销',
  'JSON Schema 校验，坏配置发不出去',
  '敏感配置加密存储，发布可要求双人审批',
  '任意版本回滚、环境对比与同步',
]

export default function Login({ onLogin }: { onLogin: (m: Me) => void }) {
  const [username, setU] = useState('')
  const [password, setP] = useState('')
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    setBusy(true); setErr('')
    try { onLogin(await post<Me>('/api/login', { username, password })) } catch (e) { setErr(e instanceof ApiError ? e.message : '登录失败') } finally { setBusy(false) }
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
          <p className="mb-8 mt-1.5 text-sm text-muted-foreground">使用你的 Dbollo 账号进入控制台</p>
          <form onSubmit={submit}>
            <Field label="用户名"><Input autoFocus value={username} onChange={e => setU(e.target.value)} autoComplete="username" /></Field>
            <Field label="密码"><Input type="password" value={password} onChange={e => setP(e.target.value)} autoComplete="current-password" /></Field>
            {err && <Banner tone="red">{err}</Banner>}
            <Button className="mt-2 h-10 w-full" disabled={busy || !username || !password}>{busy ? '登录中…' : '登录'}</Button>
          </form>
          <p className="mt-6 text-xs leading-relaxed text-muted-foreground">首次启动的默认账号是 admin / admin123，可通过环境变量 DBOLLO_ADMIN_PASSWORD 修改。</p>
        </div>
      </div>
    </div>
  )
}
