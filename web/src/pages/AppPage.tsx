import { useEffect, useState } from 'react'
import { Link, useParams, useSearchParams } from 'react-router-dom'
import { App, enc, Env, get, Namespace, post, PublicNamespace } from '../api'
import { Topbar } from '../App'
import { AppIcon, Empty, Icon, Modal, roleName, useAction, useLoad } from '../ui'
import NamespacePanel from './NamespacePanel'

export default function AppPage() {
  const { app = '' } = useParams()
  const [sp, setSp] = useSearchParams()
  const appQ = useLoad(() => get<App>(`/api/apps/${enc(app)}`), [app])
  const envs = useLoad(() => get<Env[]>('/api/envs'), [])
  const nss = useLoad(() => get<Namespace[]>(`/api/apps/${enc(app)}/namespaces`), [app])
  const env = sp.get('env') || envs.data?.[0]?.name || ''
  const cluster = sp.get('cluster') || 'default'
  const ns = sp.get('ns') || nss.data?.[0]?.name || ''
  const clusters = useLoad(() => (env ? get<string[]>(`/api/apps/${enc(app)}/envs/${enc(env)}/clusters`) : Promise.resolve([])), [app, env])
  const [newNs, setNewNs] = useState(false)
  const [newCluster, setNewCluster] = useState(false)
  const [link, setLink] = useState(false)
  const set = (k: string, v: string) => { const n = new URLSearchParams(sp); n.set(k, v); if (k === 'env') n.delete('cluster'); setSp(n, { replace: true }) }
  const a = appQ.data
  const isOwner = a?.role === 'owner'

  useEffect(() => { document.title = `${a?.name || app} · Dbollo` }, [a, app])

  if (appQ.error) return <><Topbar><Link to="/apps">应用</Link></Topbar><div className="content"><div className="card"><Empty icon="🔒" title={appQ.error} /></div></div></>
  return (
    <>
      <Topbar><Link to="/apps">应用</Link><span>/</span><b>{a?.name || app}</b></Topbar>
      <div className="content">
        <div className="page-head" style={{ alignItems: 'center' }}>
          <AppIcon id={app} size={44} />
          <div>
            <h1>{a?.name || app}</h1>
            <p className="row" style={{ gap: 8 }}><span className="mono">{app}</span>{a?.role && <span className="badge">{roleName[a.role]}</span>}{a?.description && <span>· {a.description}</span>}</p>
          </div>
          <div className="actions">
            {isOwner && <button className="btn" onClick={() => setLink(true)}><Icon name="copy" />关联公共命名空间</button>}
            {isOwner && <button className="btn" onClick={() => setNewNs(true)}><Icon name="plus" />命名空间</button>}
            <Link className="btn" to={`/apps/${app}/settings`}><Icon name="settings" />应用设置</Link>
          </div>
        </div>

        <div className="row" style={{ marginBottom: 16, flexWrap: 'wrap' }}>
          <div className="seg">
            {envs.data?.map(e => (
              <button key={e.name} className={e.name === env ? 'on' : ''} onClick={() => set('env', e.name)} title={e.description}>
                {e.name}{e.protected && <span className="lock" title="受保护环境">●</span>}
              </button>
            ))}
          </div>
          <div className="row" style={{ gap: 6 }}>
            <span className="faint" style={{ fontSize: 13 }}>集群</span>
            <select className="select" style={{ width: 'auto', minWidth: 130, height: 34, paddingTop: 0, paddingBottom: 0 }} value={cluster} onChange={e => set('cluster', e.target.value)}>
              {(clusters.data || ['default']).map(c => <option key={c} value={c}>{c}</option>)}
            </select>
            {isOwner && <button className="btn icon" title="新建集群" onClick={() => setNewCluster(true)}><Icon name="plus" /></button>}
          </div>
        </div>

        <div className="ws">
          <div className="card ns-list">
            <div className="ttl">命名空间</div>
            {nss.data?.map(n => (
              <div key={n.name} className={'ns-item' + (n.name === ns ? ' on' : '')} onClick={() => set('ns', n.name)}>
                <Icon name={n.format === 'properties' ? 'list' : 'code'} size={15} />
                <span style={{ fontWeight: 500 }}>{n.name}</span>
                {n.requireApproval && <span title="发布需要审批"><Icon name="check" size={12} /></span>}
                {n.public && <span className="badge blue" title="其他应用可以关联并覆盖">公共</span>}
                {n.linkApp && <span className="badge indigo" title={`继承 ${n.linkApp} 的公共配置，这里只写要覆盖的部分`}>关联</span>}
                <span className="fmt">{n.format}</span>
              </div>
            ))}
          </div>
          {env && ns ? (
            <NamespacePanel key={`${env}/${cluster}/${ns}`} scope={{ app, env, cluster, namespace: ns }} onNamespaceChanged={nss.reload} />
          ) : <div className="card"><Empty title="选择一个命名空间" /></div>}
        </div>
      </div>
      {newNs && <CreateNamespace app={app} onClose={() => setNewNs(false)} onDone={n => { nss.reload(); set('ns', n) }} />}
      {link && <LinkNamespace app={app} onClose={() => setLink(false)} onDone={n => { nss.reload(); set('ns', n) }} />}
      {newCluster && <CreateCluster app={app} env={env} onClose={() => setNewCluster(false)} onDone={c => { clusters.reload(); set('cluster', c) }} />}
    </>
  )
}

function CreateNamespace({ app, onClose, onDone }: { app: string; onClose: () => void; onDone: (n: string) => void }) {
  const [f, setF] = useState({ name: '', format: 'properties', description: '', public: false })
  const { busy, run } = useAction()
  return (
    <Modal title="新建命名空间" onClose={onClose} footer={<><button className="btn" onClick={onClose}>取消</button>
      <button className="btn primary" disabled={busy || !f.name} onClick={() => run(() => post(`/api/apps/${enc(app)}/namespaces`, f), '命名空间已创建').then(() => { onDone(f.name); onClose() }).catch(() => {})}>创建</button></>}>
      <label className="field"><span>名称</span><input className="input mono" autoFocus placeholder="datasource" value={f.name} onChange={e => setF({ ...f, name: e.target.value.trim() })} /></label>
      <div className="field"><span>格式</span>
        <div className="seg">{['properties', 'json', 'yaml', 'text'].map(x => <button key={x} type="button" className={f.format === x ? 'on' : ''} onClick={() => setF({ ...f, format: x })}>{x}</button>)}</div>
        <span className="hint">properties 按 key 逐条管理；json / yaml / text 作为整篇文档编辑，json 和 yaml 发布前会检查语法。</span>
      </div>
      <label className="field"><span>描述</span><input className="input" value={f.description} onChange={e => setF({ ...f, description: e.target.value })} /></label>
      <div className="field"><label className="check"><input type="checkbox" checked={f.public} onChange={e => setF({ ...f, public: e.target.checked })} />设为公共命名空间</label>
        <span className="hint">其他应用可以关联它，并按应用覆盖部分配置。公共命名空间的名称在整个实例里唯一，建议加前缀，比如 common.redis。</span></div>
    </Modal>
  )
}

function LinkNamespace({ app, onClose, onDone }: { app: string; onClose: () => void; onDone: (n: string) => void }) {
  const list = useLoad(() => get<PublicNamespace[]>('/api/public-namespaces'), [])
  const [pick, setPick] = useState<PublicNamespace | null>(null)
  const { busy, run } = useAction()
  const items = (list.data || []).filter(p => p.app !== app)
  return (
    <Modal title="关联公共命名空间" onClose={onClose} footer={<><button className="btn" onClick={onClose}>取消</button>
      <button className="btn primary" disabled={busy || !pick} onClick={() => pick && run(() => post(`/api/apps/${enc(app)}/links`, { app: pick.app, namespace: pick.name }), '已关联').then(() => { onDone(pick.name); onClose() }).catch(() => {})}>关联</button></>}>
      <p className="faint" style={{ marginTop: 0 }}>关联后，这个应用会读到公共命名空间的已发布配置。需要不同的值时，在本应用里写同名配置并发布即可覆盖；没写的配置一直跟随公共配置。</p>
      {!list.data ? null : items.length === 0 ? <Empty title="还没有可以关联的公共命名空间" /> : (
        <div className="pick-list">
          {items.map(p => {
            const done = p.links.includes(app)
            return (
              <label key={p.app + '/' + p.name} className={'pick' + (pick === p ? ' on' : '')} style={{ opacity: done ? 0.55 : 1 }}>
                <input type="radio" name="pub" disabled={done} checked={pick === p} onChange={() => setPick(p)} />
                <div className="grow">
                  <div><b className="mono">{p.name}</b> <span className="fmt">{p.format}</span> {done && <span className="badge">已关联</span>}</div>
                  <div className="faint" style={{ fontSize: 12.5 }}>{p.appName || p.app}{p.description && ' · ' + p.description} · {p.links.length} 个应用在用</div>
                </div>
              </label>
            )
          })}
        </div>
      )}
    </Modal>
  )
}

function CreateCluster({ app, env, onClose, onDone }: { app: string; env: string; onClose: () => void; onDone: (c: string) => void }) {
  const [name, setName] = useState('')
  const { busy, run } = useAction()
  return (
    <Modal title={`在 ${env} 新建集群`} onClose={onClose} footer={<><button className="btn" onClick={onClose}>取消</button>
      <button className="btn primary" disabled={busy || !name} onClick={() => run(() => post(`/api/apps/${enc(app)}/envs/${enc(env)}/clusters`, { name }), '集群已创建').then(() => { onDone(name); onClose() }).catch(() => {})}>创建</button></>}>
      <label className="field"><span>集群名</span><input className="input mono" autoFocus placeholder="shanghai-az1" value={name} onChange={e => setName(e.target.value.trim())} />
        <span className="hint">集群里没有发布过的命名空间，客户端会自动读取 default 集群的配置。</span></label>
    </Modal>
  )
}
