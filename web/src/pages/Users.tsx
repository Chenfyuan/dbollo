import { useState } from 'react'
import { ApiError, Env, get, post, User } from '../api'
import { Topbar } from '../App'
import { fmtTime, Icon, Modal, useAction, useLoad } from '../ui'

export default function Users() {
  const users = useLoad(() => get<User[]>('/api/users'), [])
  const envs = useLoad(() => get<Env[]>('/api/envs'), [])
  const [newUser, setNewUser] = useState(false)
  const [newEnv, setNewEnv] = useState(false)
  return (
    <>
      <Topbar><b>用户与环境</b></Topbar>
      <div className="content">
        <div className="page-head"><div><h1>用户与环境</h1><p>管理员可以添加用户、创建环境。应用内的权限在各应用的「成员与权限」里分配。</p></div></div>
        <div style={{ display: 'grid', gridTemplateColumns: 'minmax(0,1.4fr) minmax(0,1fr)', gap: 18, alignItems: 'start' }}>
          <div className="card">
            <div className="card-h"><h3>用户</h3><div className="actions"><button className="btn primary sm" onClick={() => setNewUser(true)}><Icon name="plus" size={14} />添加用户</button></div></div>
            <table className="tbl"><thead><tr><th>用户</th><th>角色</th><th>创建时间</th></tr></thead>
              <tbody>{users.data?.map(u => (
                <tr key={u.username}><td><div>{u.display || u.username}</div><div className="faint mono" style={{ fontSize: 12 }}>{u.username}</div></td>
                  <td>{u.admin ? <span className="badge indigo">管理员</span> : <span className="badge">成员</span>}</td><td className="faint">{fmtTime(u.createdAt)}</td></tr>))}</tbody></table>
          </div>
          <div className="card">
            <div className="card-h"><h3>环境</h3><div className="actions"><button className="btn sm" onClick={() => setNewEnv(true)}><Icon name="plus" size={14} />新建环境</button></div></div>
            <table className="tbl"><tbody>{envs.data?.map(e => (
              <tr key={e.name}><td className="mono" style={{ fontWeight: 600 }}>{e.name}</td><td className="muted">{e.description}</td><td className="acts">{e.protected && <span className="badge amber">受保护</span>}</td></tr>))}</tbody></table>
            <div className="card-b faint" style={{ fontSize: 12.5 }}>所有环境由同一个 Dbollo 实例管理，不需要像 Apollo 那样为每个环境单独部署 Config Service 和数据库。受保护环境在发布时会额外提醒。</div>
          </div>
        </div>
      </div>
      {newUser && <NewUser onClose={() => setNewUser(false)} onDone={users.reload} />}
      {newEnv && <NewEnv onClose={() => setNewEnv(false)} onDone={envs.reload} />}
    </>
  )
}

function NewUser({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const [f, setF] = useState({ username: '', display: '', password: '', admin: false })
  const [err, setErr] = useState('')
  const { busy, run } = useAction()
  return (
    <Modal title="添加用户" onClose={onClose} footer={<><button className="btn" onClick={onClose}>取消</button>
      <button className="btn primary" disabled={busy || !f.username || f.password.length < 8} onClick={() => run(() => post('/api/users', f), '用户已创建').then(() => { onDone(); onClose() }).catch(e => e instanceof ApiError && setErr(e.message))}>创建</button></>}>
      <label className="field"><span>用户名</span><input className="input mono" autoFocus value={f.username} onChange={e => setF({ ...f, username: e.target.value.trim() })} /></label>
      <label className="field"><span>显示名</span><input className="input" value={f.display} onChange={e => setF({ ...f, display: e.target.value })} /></label>
      <label className="field"><span>初始密码</span><input className="input" type="password" value={f.password} onChange={e => setF({ ...f, password: e.target.value })} /><span className="hint">至少 8 位，用户登录后可自行修改。</span></label>
      <label className="check"><input type="checkbox" checked={f.admin} onChange={e => setF({ ...f, admin: e.target.checked })} />设为管理员（可访问所有应用）</label>
      {err && <div className="banner red" style={{ marginTop: 12 }}>{err}</div>}
    </Modal>
  )
}

function NewEnv({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const [f, setF] = useState({ name: '', description: '', protected: false })
  const { busy, run } = useAction()
  return (
    <Modal title="新建环境" onClose={onClose} footer={<><button className="btn" onClick={onClose}>取消</button>
      <button className="btn primary" disabled={busy || !f.name} onClick={() => run(() => post('/api/envs', f), '环境已创建').then(() => { onDone(); onClose() }).catch(() => {})}>创建</button></>}>
      <label className="field"><span>名称</span><input className="input mono" autoFocus placeholder="SIT" value={f.name} onChange={e => setF({ ...f, name: e.target.value.trim().toUpperCase() })} /></label>
      <label className="field"><span>描述</span><input className="input" value={f.description} onChange={e => setF({ ...f, description: e.target.value })} /></label>
      <label className="check"><input type="checkbox" checked={f.protected} onChange={e => setF({ ...f, protected: e.target.checked })} />受保护环境（发布时额外提醒）</label>
    </Modal>
  )
}
