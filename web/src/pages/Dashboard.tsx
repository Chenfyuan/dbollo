import { useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { App, ApiError, AuditEntry, get, Overview, post } from '../api'
import { Topbar } from '../App'
import { AppIcon, Empty, Icon, Modal, roleName, timeAgo, useAction, useLoad } from '../ui'
import { actionText } from './Audit'

export default function Dashboard({ appsOnly }: { appsOnly?: boolean }) {
  const apps = useLoad(() => get<App[]>('/api/apps'), [])
  const ov = useLoad(() => (appsOnly ? Promise.resolve(null) : get<Overview>('/api/overview')), [appsOnly])
  const recent = useLoad(() => (appsOnly ? Promise.resolve([]) : get<AuditEntry[]>('/api/audit?limit=8')), [appsOnly])
  const [creating, setCreating] = useState(false)
  const [filter, setFilter] = useState('')
  const list = (apps.data || []).filter(a => !filter || (a.id + a.name + a.description).toLowerCase().includes(filter.toLowerCase()))
  const o = ov.data

  return (
    <>
      <Topbar>{appsOnly ? <b>应用</b> : <b>概览</b>}</Topbar>
      <div className="content">
        <div className="page-head">
          <div><h1>{appsOnly ? '应用' : '概览'}</h1><p>{appsOnly ? '你有权限访问的所有应用' : '配置中心的运行状态和最近动态'}</p></div>
          <div className="actions"><button className="btn primary" onClick={() => setCreating(true)}><Icon name="plus" />新建应用</button></div>
        </div>
        {o && (
          <div className="stats">
            <Stat l="应用" n={o.apps} /><Stat l="命名空间" n={o.namespaces} /><Stat l="今日发布" n={o.releasesToday} />
            <Stat l="待审批" n={o.openRequests} tone={o.openRequests ? 'var(--amber)' : undefined} />
            <Stat l="进行中灰度" n={o.activeGrays} tone={o.activeGrays ? 'var(--amber)' : undefined} />
            <Stat l="在线实例" n={o.onlineInstances} sub={`${o.watchers} 个实时连接`} />
          </div>
        )}
        <div style={{ display: 'grid', gridTemplateColumns: appsOnly ? '1fr' : 'minmax(0,1fr) 340px', gap: 18, alignItems: 'start' }}>
          <div>
            {!appsOnly && <div className="row" style={{ marginBottom: 12 }}><h2>应用</h2></div>}
            {(apps.data?.length || 0) > 6 && <input className="input" style={{ marginBottom: 12, maxWidth: 320 }} placeholder="筛选应用…" value={filter} onChange={e => setFilter(e.target.value)} />}
            {apps.data && !apps.data.length ? (
              <div className="card"><Empty icon="🧩" title="还没有应用">新建一个应用，Dbollo 会为每个环境建好 default 集群和 application 命名空间。<div style={{ marginTop: 14 }}><button className="btn primary" onClick={() => setCreating(true)}><Icon name="plus" />新建应用</button></div></Empty></div>
            ) : (
              <div className="apps">
                {list.map(a => (
                  <Link key={a.id} to={`/apps/${a.id}`} className="card app-card">
                    <div className="row">
                      <AppIcon id={a.id} />
                      <div className="grow"><div style={{ fontWeight: 600 }}>{a.name || a.id}</div><div className="id">{a.id}</div></div>
                      {a.role && <span className="badge">{roleName[a.role] || a.role}</span>}
                    </div>
                    <div className="desc">{a.description || <span className="faint">暂无描述</span>}</div>
                    <div className="row faint" style={{ fontSize: 12.5 }}><span>{a.namespaces} 个命名空间</span><span>·</span><span>负责人 {a.owner}</span>{a.clientAuth && <span className="badge indigo" style={{ marginLeft: 'auto' }}><Icon name="lock" size={11} />客户端鉴权</span>}</div>
                  </Link>
                ))}
              </div>
            )}
          </div>
          {!appsOnly && (
            <div className="card">
              <div className="card-h"><h3>最近动态</h3><div className="actions"><Link to="/audit" style={{ fontSize: 13 }}>全部</Link></div></div>
              <div className="card-b" style={{ paddingTop: 8, paddingBottom: 8 }}>
                {recent.data && !recent.data.length && <div className="faint" style={{ padding: '14px 0' }}>暂无动态</div>}
                {recent.data?.map(r => (
                  <div key={r.id} style={{ padding: '9px 0', borderBottom: '1px solid var(--border)', fontSize: 13 }}>
                    <div><b>{r.actor}</b> {actionText(r.action)} {r.app && <Link to={`/apps/${r.app}`} className="mono">{r.app}</Link>}</div>
                    <div className="faint" style={{ fontSize: 12 }}>{[r.env, r.cluster !== 'default' ? r.cluster : '', r.namespace].filter(Boolean).join(' / ')} · {timeAgo(r.ts)}</div>
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>
      </div>
      {creating && <CreateApp onClose={() => setCreating(false)} />}
    </>
  )
}

function Stat({ l, n, sub, tone }: { l: string; n: number; sub?: string; tone?: string }) {
  return <div className="card stat"><div className="l">{l}</div><div className="n" style={{ color: tone }}>{n}</div>{sub && <div className="faint" style={{ fontSize: 12 }}>{sub}</div>}</div>
}

function CreateApp({ onClose }: { onClose: () => void }) {
  const [f, setF] = useState({ id: '', name: '', description: '' })
  const [err, setErr] = useState('')
  const { busy, run } = useAction()
  const nav = useNavigate()
  const submit = async () => {
    setErr('')
    try {
      await run(() => post('/api/apps', f), '应用已创建')
      nav('/apps/' + f.id)
    } catch (e) { if (e instanceof ApiError) setErr(e.message) }
  }
  return (
    <Modal title="新建应用" onClose={onClose} footer={<><button className="btn" onClick={onClose}>取消</button><button className="btn primary" disabled={busy || !f.id} onClick={submit}>创建</button></>}>
      <label className="field"><span>应用 ID</span><input className="input mono" autoFocus placeholder="order-service" value={f.id} onChange={e => setF({ ...f, id: e.target.value.trim() })} /><span className="hint">客户端用它拉取配置，创建后不能修改。小写字母、数字、- 和 _。</span></label>
      <label className="field"><span>名称</span><input className="input" placeholder="订单服务" value={f.name} onChange={e => setF({ ...f, name: e.target.value })} /></label>
      <label className="field"><span>描述</span><input className="input" value={f.description} onChange={e => setF({ ...f, description: e.target.value })} /></label>
      {err && <div className="banner red">{err}</div>}
    </Modal>
  )
}
