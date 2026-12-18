import { useState } from 'react'
import { post } from '../api'
import { Topbar, useSession } from '../App'
import { Icon, useAction } from '../ui'

export const MIN_PASSWORD = 8
export const MAX_PASSWORD_BYTES = 72

/** The same rules the server checks, so the form can say what's wrong before submitting. */
export function passwordProblems(f: { old: string; next: string; confirm: string }, username: string): string[] {
  const out: string[] = []
  if (!f.old) out.push('请输入当前密码')
  if (!f.next) return [...out, '请输入新密码']
  if ([...f.next].length < MIN_PASSWORD) out.push(`新密码至少 ${MIN_PASSWORD} 位`)
  if (new TextEncoder().encode(f.next).length > MAX_PASSWORD_BYTES) out.push(`新密码最多 ${MAX_PASSWORD_BYTES} 个字节（约 24 个汉字）`)
  if (f.next !== f.next.trim()) out.push('新密码首尾不能有空格')
  if (f.next.toLowerCase() === username.toLowerCase()) out.push('新密码不能和用户名相同')
  if (f.old && f.next === f.old) out.push('新密码不能和当前密码相同')
  if (f.confirm !== f.next) out.push('两次输入的新密码不一致')
  return out
}

export default function Account() {
  const { me } = useSession()
  const [f, setF] = useState({ old: '', next: '', confirm: '' })
  const [show, setShow] = useState(false)
  const [tried, setTried] = useState(false)
  const [serverErr, setServerErr] = useState('')
  const { busy, run } = useAction()
  if (!me) return null
  const problems = passwordProblems(f, me.user)
  const submit = async () => {
    setTried(true)
    setServerErr('')
    if (problems.length) return
    try {
      await run(() => post('/api/me/password', { old: f.old, new: f.next }), '密码已修改，其他设备上的登录已退出')
      setF({ old: '', next: '', confirm: '' })
      setTried(false)
    } catch (e) { setServerErr(e instanceof Error ? e.message : String(e)) }
  }
  const set = (k: keyof typeof f) => (e: React.ChangeEvent<HTMLInputElement>) => { setF({ ...f, [k]: e.target.value }); setServerErr('') }
  const type = show ? 'text' : 'password'
  return (
    <>
      <Topbar><b>账号设置</b></Topbar>
      <div className="content">
        <div className="page-head"><div><h1>账号设置</h1><p>你登录控制台用的账号。</p></div></div>
        <div className="card" style={{ maxWidth: 560 }}>
          <div className="card-h"><Icon name="users" /><h3>基本信息</h3></div>
          <div className="card-b">
            <dl className="kv">
              <dt>用户名</dt><dd className="mono">{me.user}</dd>
              <dt>显示名</dt><dd>{me.display || <span className="faint">未设置</span>}</dd>
              <dt>角色</dt><dd>{me.admin ? <span className="badge indigo">管理员</span> : '普通用户'}</dd>
            </dl>
          </div>
        </div>
        <div className="card" style={{ maxWidth: 560, marginTop: 16 }}>
          <div className="card-h"><Icon name="key" /><h3>修改密码</h3>
            <div className="actions"><button className="btn ghost sm" onClick={() => setShow(s => !s)}><Icon name="eye" size={13} />{show ? '隐藏' : '显示'}密码</button></div>
          </div>
          <form className="card-b" onSubmit={e => { e.preventDefault(); submit() }}>
            <input type="text" autoComplete="username" value={me.user} readOnly hidden />
            <label className="field"><span>当前密码</span><input className="input" type={type} autoComplete="current-password" value={f.old} onChange={set('old')} /></label>
            <label className="field"><span>新密码</span><input className="input" type={type} autoComplete="new-password" value={f.next} onChange={set('next')} />
              <span className="hint">至少 {MIN_PASSWORD} 位，不能和用户名相同，首尾不能有空格。</span></label>
            <label className="field"><span>再输一次新密码</span><input className="input" type={type} autoComplete="new-password" value={f.confirm} onChange={set('confirm')} /></label>
            {(tried && problems.length > 0 || serverErr) && <div className="banner red">{serverErr || problems[0]}</div>}
            <div className="banner blue" style={{ marginBottom: 16 }}>改完后，你在其他浏览器和设备上的登录会全部退出，这里保持登录。Open API 访问令牌不受影响。</div>
            <button className="btn primary" type="submit" disabled={busy}>修改密码</button>
          </form>
        </div>
      </div>
    </>
  )
}
