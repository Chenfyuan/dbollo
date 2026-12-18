import { useState } from 'react'
import { ApiError, Me, post } from '../api'
import { Logo } from '../ui'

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
    <div className="login">
      <div className="hero">
        <div style={{ display: 'flex', alignItems: 'center', gap: 10, fontWeight: 650, fontSize: 18, color: '#fff' }}>
          <Logo size={34} />
          <span>Dbollo <span style={{ fontWeight: 500, color: '#cbd5e1', fontSize: 15 }}>大菠萝配置中心</span></span>
        </div>
        <div>
          <h1>配置改动，<br />毫秒级送达每一个实例。</h1>
          <ul>
            <li>SSE 实时推送，无需数据库轮询</li>
            <li>按比例 / IP / 标签灰度，一键全量或撤销</li>
            <li>JSON Schema 校验，坏配置发不出去</li>
            <li>敏感配置加密存储，发布可要求双人审批</li>
            <li>任意版本回滚、环境对比与同步</li>
          </ul>
        </div>
        <div style={{ color: '#64748b', fontSize: 12.5 }}>单个二进制，零外部依赖即可运行</div>
      </div>
      <div className="form">
        <div>
          <h1 style={{ marginBottom: 6 }}>登录</h1>
          <p className="muted" style={{ marginTop: 0, marginBottom: 26 }}>使用你的 Dbollo 账号进入控制台</p>
          <form onSubmit={submit}>
            <label className="field"><span>用户名</span><input className="input" autoFocus value={username} onChange={e => setU(e.target.value)} autoComplete="username" /></label>
            <label className="field"><span>密码</span><input className="input" type="password" value={password} onChange={e => setP(e.target.value)} autoComplete="current-password" /></label>
            {err && <div className="banner red" style={{ marginBottom: 14 }}>{err}</div>}
            <button className="btn primary" style={{ width: '100%', height: 40 }} disabled={busy || !username || !password}>{busy ? '登录中…' : '登录'}</button>
          </form>
          <p className="faint" style={{ fontSize: 12.5, marginTop: 18 }}>首次启动的默认账号是 admin / admin123，可通过环境变量 DBOLLO_ADMIN_PASSWORD 修改。</p>
        </div>
      </div>
    </div>
  )
}
