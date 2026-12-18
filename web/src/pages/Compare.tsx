import { useEffect, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { App, CompareRow, enc, Env, get, Namespace, post } from '../api'
import { Topbar } from '../App'
import { Confirm, Empty, Icon, useAction, useLoad } from '../ui'

export default function Compare() {
  const apps = useLoad(() => get<App[]>('/api/apps'), [])
  const envs = useLoad(() => get<Env[]>('/api/envs'), [])
  const [sp] = useSearchParams()
  const [app, setApp] = useState(sp.get('app') || '')
  const [ns, setNs] = useState(sp.get('ns') || 'application')
  const [left, setLeft] = useState(sp.get('from') || 'DEV')
  const [right, setRight] = useState(sp.get('to') || 'FAT')
  const [lc, setLc] = useState('default')
  const [rc, setRc] = useState('default')
  const [source, setSource] = useState<'release' | 'draft'>('release')
  const [onlyDiff, setOnlyDiff] = useState(true)
  const [sel, setSel] = useState<string[]>([])
  const [syncing, setSyncing] = useState(false)
  const { run } = useAction()
  useEffect(() => { if (!app && apps.data?.length) setApp(apps.data[0].id) }, [apps.data]) // eslint-disable-line
  const nss = useLoad(() => (app ? get<Namespace[]>(`/api/apps/${enc(app)}/namespaces`) : Promise.resolve([])), [app])
  const lcs = useLoad(() => (app ? get<string[]>(`/api/apps/${enc(app)}/envs/${left}/clusters`) : Promise.resolve(['default'])), [app, left])
  const rcs = useLoad(() => (app ? get<string[]>(`/api/apps/${enc(app)}/envs/${right}/clusters`) : Promise.resolve(['default'])), [app, right])
  const q = `app=${enc(app)}&ns=${enc(ns)}&leftEnv=${left}&rightEnv=${right}&leftCluster=${lc}&rightCluster=${rc}&source=${source}`
  const rows = useLoad(() => (app && ns ? get<CompareRow[]>('/api/compare?' + q) : Promise.resolve([])), [q])
  useEffect(() => setSel([]), [q])
  const shown = (rows.data || []).filter(r => !onlyDiff || !r.same)
  const diffCount = (rows.data || []).filter(r => !r.same).length
  const sel_ = (k: string) => setSel(s => s.includes(k) ? s.filter(x => x !== k) : [...s, k])
  const selectable = shown.filter(r => !r.same && r.inLeft && !r.secret)
  return (
    <>
      <Topbar><b>环境对比</b></Topbar>
      <div className="content">
        <div className="page-head"><div><h1>环境对比与同步</h1><p>比较同一命名空间在两个环境或集群里的配置，把需要的 key 同步到目标环境的草稿（不会直接发布）。</p></div></div>
        <div className="card" style={{ marginBottom: 16 }}>
          <div className="card-b row" style={{ flexWrap: 'wrap', gap: 14 }}>
            <Sel label="应用" value={app} onChange={setApp} opts={(apps.data || []).map(a => [a.id, a.name ? `${a.name} (${a.id})` : a.id])} />
            <Sel label="命名空间" value={ns} onChange={setNs} opts={(nss.data || []).map(n => [n.name, n.name])} />
            <Sel label="源环境" value={left} onChange={setLeft} opts={(envs.data || []).map(e => [e.name, e.name])} />
            <Sel label="源集群" value={lc} onChange={setLc} opts={(lcs.data || ['default']).map(c => [c, c])} />
            <span style={{ fontSize: 18, color: 'var(--text-3)', paddingTop: 18 }}>→</span>
            <Sel label="目标环境" value={right} onChange={setRight} opts={(envs.data || []).map(e => [e.name, e.name])} />
            <Sel label="目标集群" value={rc} onChange={setRc} opts={(rcs.data || ['default']).map(c => [c, c])} />
            <div className="field" style={{ margin: 0 }}><span>比较对象</span><div className="seg"><button className={source === 'release' ? 'on' : ''} onClick={() => setSource('release')}>线上版本</button><button className={source === 'draft' ? 'on' : ''} onClick={() => setSource('draft')}>草稿</button></div></div>
          </div>
        </div>
        <div className="card">
          <div className="card-h">
            <h3>{diffCount ? `${diffCount} 个 key 不一致` : rows.data ? '两边完全一致' : ''}</h3>
            <div className="actions">
              <label className="check" style={{ fontSize: 13 }}><input type="checkbox" checked={onlyDiff} onChange={e => setOnlyDiff(e.target.checked)} />只看差异</label>
              <button className="btn primary" disabled={!sel.length} onClick={() => setSyncing(true)}><Icon name="compare" />同步所选到 {right}{sel.length > 0 && ` (${sel.length})`}</button>
            </div>
          </div>
          {!shown.length ? <Empty icon="🟰" title={rows.data?.length ? '没有差异' : '两边都没有配置'} /> : (
            <table className="tbl">
              <thead><tr><th style={{ width: 36 }}><input type="checkbox" checked={sel.length > 0 && sel.length === selectable.length} onChange={e => setSel(e.target.checked ? selectable.map(r => r.key) : [])} style={{ accentColor: 'var(--accent)' }} /></th><th>Key</th><th>{left}{lc !== 'default' && ' / ' + lc}</th><th>{right}{rc !== 'default' && ' / ' + rc}</th></tr></thead>
              <tbody>{shown.map(r => (
                <tr key={r.key} style={{ background: r.same ? undefined : !r.inRight ? '#f0fdf4' : !r.inLeft ? '#fef2f2' : '#fffbeb' }}>
                  <td><input type="checkbox" disabled={r.same || !r.inLeft || r.secret} checked={sel.includes(r.key)} onChange={() => sel_(r.key)} style={{ accentColor: 'var(--accent)' }} /></td>
                  <td className="key">{r.key}{r.secret && ' 🔒'}</td>
                  <td className="val">{r.inLeft ? r.left : <span className="faint">（不存在）</span>}</td>
                  <td className="val">{r.inRight ? r.right : <span className="faint">（不存在）</span>}</td>
                </tr>))}</tbody>
            </table>
          )}
        </div>
      </div>
      {syncing && <Confirm title={`同步 ${sel.length} 个 key 到 ${right}？`} body={<>会把源环境{source === 'release' ? '线上版本' : '草稿'}里这些 key 的值写入 <b>{right} / {rc}</b> 的草稿，需要在目标环境确认后再发布。敏感配置不参与同步。</>} okText="同步到草稿"
        onOk={() => run(() => post('/api/sync', { from: { app, env: left, cluster: lc, namespace: ns }, to: { app, env: right, cluster: rc, namespace: ns }, keys: sel, source }), '已同步到目标环境草稿').then(rows.reload)} onClose={() => setSyncing(false)} />}
    </>
  )
}

function Sel({ label, value, onChange, opts }: { label: string; value: string; onChange: (v: string) => void; opts: string[][] }) {
  return <label className="field" style={{ margin: 0, minWidth: 130 }}><span>{label}</span><select className="select" value={value} onChange={e => onChange(e.target.value)}>{opts.map(([v, l]) => <option key={v} value={v}>{l}</option>)}</select></label>
}
