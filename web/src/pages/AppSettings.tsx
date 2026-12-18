import { useEffect, useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { App, del, enc, Env, get, Member, post, put, Token, User, Webhook } from '../api'
import { Topbar, useSession } from '../App'
import { AppControls } from './ReleaseControls'
import { lastStatusBadge, WebhookDeliveries } from './WebhookDeliveries'
import { AppIcon, Confirm, copy, Empty, fmtTime, Icon, Modal, roleName, timeAgo, useAction, useLoad, useToast } from '../ui'

type Tab = 'general' | 'members' | 'controls' | 'tokens' | 'webhooks' | 'access'

export default function AppSettings() {
  const { app = '' } = useParams()
  const a = useLoad(() => get<App>(`/api/apps/${enc(app)}`), [app])
  const [tab, setTab] = useState<Tab>('general')
  const isOwner = a.data?.role === 'owner'
  return (
    <>
      <Topbar><Link to="/apps">应用</Link><span>/</span><Link to={`/apps/${app}`}>{a.data?.name || app}</Link><span>/</span><b>设置</b></Topbar>
      <div className="content">
        <div className="page-head" style={{ alignItems: 'center' }}><AppIcon id={app} size={44} /><div><h1>应用设置</h1><p className="mono">{app}</p></div></div>
        <div className="card">
          <div className="tabs" style={{ padding: '0 10px' }}>
            {([['general', '基本信息'], ['members', '成员与权限'], ['controls', '发布管控'], ['tokens', '访问令牌'], ['webhooks', 'Webhook'], ['access', '接入指南']] as const).map(([k, l]) => <button key={k} className={tab === k ? 'on' : ''} onClick={() => setTab(k)}>{l}</button>)}
          </div>
          {a.data && tab === 'general' && <General a={a.data} isOwner={isOwner} onSaved={a.reload} />}
          {tab === 'members' && <Members app={app} isOwner={isOwner} />}
          {tab === 'controls' && <AppControls app={app} isOwner={isOwner} />}
          {tab === 'tokens' && <Tokens app={app} isOwner={isOwner} />}
          {tab === 'webhooks' && <Webhooks app={app} isOwner={isOwner} />}
          {tab === 'access' && <Access app={app} />}
        </div>
      </div>
    </>
  )
}

function General({ a, isOwner, onSaved }: { a: App; isOwner: boolean; onSaved: () => void }) {
  const [f, setF] = useState({ name: a.name, description: a.description, clientAuth: a.clientAuth })
  const [deleting, setDeleting] = useState(false)
  const { busy, run } = useAction()
  const nav = useNavigate()
  return (
    <div className="card-b" style={{ maxWidth: 680 }}>
      <label className="field"><span>名称</span><input className="input" disabled={!isOwner} value={f.name} onChange={e => setF({ ...f, name: e.target.value })} /></label>
      <label className="field"><span>描述</span><input className="input" disabled={!isOwner} value={f.description} onChange={e => setF({ ...f, description: e.target.value })} /></label>
      <label className="check" style={{ marginBottom: 18 }}><input type="checkbox" disabled={!isOwner} checked={f.clientAuth} onChange={e => setF({ ...f, clientAuth: e.target.checked })} />
        <span><b>客户端必须携带访问令牌</b> <span className="muted">· 关闭时匿名客户端可以读取非敏感配置；敏感配置始终需要令牌</span></span></label>
      {isOwner ? <div className="row">
        <button className="btn primary" disabled={busy} onClick={() => run(() => put(`/api/apps/${enc(a.id)}`, f), '已保存').then(onSaved)}>保存</button>
        <button className="btn danger" style={{ marginLeft: 'auto' }} onClick={() => setDeleting(true)}><Icon name="trash" />删除应用</button>
      </div> : <div className="faint">只有应用负责人可以修改。</div>}
      <dl className="kv" style={{ marginTop: 26 }}><dt>创建时间</dt><dd>{fmtTime(a.createdAt)}</dd><dt>负责人</dt><dd>{a.owner}</dd></dl>
      {deleting && <Confirm title={`删除应用 ${a.id}？`} danger okText="永久删除" body="所有环境的配置、发布历史、令牌和 Webhook 都会被删除，客户端将无法再拉取配置。此操作不能撤销。"
        onOk={() => run(() => del(`/api/apps/${enc(a.id)}`), '应用已删除').then(() => nav('/apps'))} onClose={() => setDeleting(false)} />}
    </div>
  )
}

function Members({ app, isOwner }: { app: string; isOwner: boolean }) {
  const list = useLoad(() => get<Member[]>(`/api/apps/${enc(app)}/members`), [app])
  const users = useLoad(() => (isOwner ? get<User[]>('/api/users').catch(() => []) : Promise.resolve([] as User[])), [isOwner])
  const [user, setUser] = useState('')
  const [role, setRole] = useState('editor')
  const { busy, run } = useAction()
  const { me } = useSession()
  const set = (u: string, r: string) => run(() => (r ? put(`/api/apps/${enc(app)}/members/${enc(u)}`, { role: r }) : del(`/api/apps/${enc(app)}/members/${enc(u)}`)), r ? '权限已更新' : '已移除').then(list.reload)
  const candidates = (users.data || []).filter(u => !list.data?.some(m => m.username === u.username))
  return (
    <div>
      <div className="card-b faint" style={{ fontSize: 13, paddingBottom: 6 }}>负责人：管理成员、命名空间、令牌，审批发布 · 编辑者：修改和发布配置 · 只读：查看配置和历史（看不到敏感值）</div>
      {isOwner && <div className="row card-b" style={{ paddingTop: 8 }}>
        <select className="select" style={{ maxWidth: 240 }} value={user} onChange={e => setUser(e.target.value)}><option value="">选择用户…</option>{candidates.map(u => <option key={u.username} value={u.username}>{u.display || u.username} ({u.username})</option>)}</select>
        <select className="select" style={{ maxWidth: 140 }} value={role} onChange={e => setRole(e.target.value)}>{['owner', 'editor', 'viewer'].map(r => <option key={r} value={r}>{roleName[r]}</option>)}</select>
        <button className="btn primary" disabled={!user || busy} onClick={() => set(user, role).then(() => setUser(''))}>添加成员</button>
      </div>}
      <table className="tbl"><thead><tr><th>成员</th><th>角色</th>{isOwner && <th />}</tr></thead>
        <tbody>{list.data?.map(m => (
          <tr key={m.username}>
            <td><div className="row" style={{ gap: 10 }}><div className="avatar" style={{ background: '#64748b' }}>{(m.display || m.username).slice(0, 1).toUpperCase()}</div><div><div>{m.display || m.username}{m.username === me.user && <span className="faint">（你）</span>}</div><div className="faint mono" style={{ fontSize: 12 }}>{m.username}</div></div></div></td>
            <td>{isOwner ? <select className="select" style={{ width: 130 }} value={m.role} onChange={e => set(m.username, e.target.value)}>{['owner', 'editor', 'viewer'].map(r => <option key={r} value={r}>{roleName[r]}</option>)}</select> : <span className="badge">{roleName[m.role]}</span>}</td>
            {isOwner && <td className="acts"><button className="btn ghost sm danger" onClick={() => set(m.username, '')}>移除</button></td>}
          </tr>))}</tbody></table>
    </div>
  )
}

const scopeName: Record<string, string> = { client: '客户端读取配置', 'openapi:read': 'Open API 只读', 'openapi:write': 'Open API 读写与发布' }

function Tokens({ app, isOwner }: { app: string; isOwner: boolean }) {
  const list = useLoad(() => get<Token[]>(`/api/apps/${enc(app)}/tokens`), [app])
  const envs = useLoad(() => get<Env[]>('/api/envs'), [])
  const [creating, setCreating] = useState(false)
  const [created, setCreated] = useState<Token | null>(null)
  const [f, setF] = useState({ name: '', scope: 'client', env: '' })
  const [revoking, setRevoking] = useState<Token | null>(null)
  const { busy, run } = useAction()
  const toast = useToast()
  return (
    <div>
      <div className="card-h"><div className="faint" style={{ fontSize: 13 }}>令牌只在创建时显示一次，服务端只保存它的哈希。</div>
        {isOwner && <div className="actions"><button className="btn primary" onClick={() => setCreating(true)}><Icon name="key" />创建令牌</button></div>}</div>
      {list.data && !list.data.length ? <Empty icon="🔑" title="还没有访问令牌">客户端读取敏感配置、或应用开启了客户端鉴权时需要令牌；CI 等系统通过 Open API 管理配置也用它。</Empty> : (
        <table className="tbl"><thead><tr><th>名称</th><th>前缀</th><th>权限</th><th>环境</th><th>最近使用</th><th>创建</th>{isOwner && <th />}</tr></thead>
          <tbody>{list.data?.map(t => (
            <tr key={t.id}><td style={{ fontWeight: 500 }}>{t.name}</td><td className="mono">{t.prefix}…</td><td><span className="badge indigo">{scopeName[t.scope]}</span></td><td>{t.env || <span className="faint">全部</span>}</td>
              <td className="faint">{t.lastUsedAt ? timeAgo(t.lastUsedAt) : '从未'}</td><td className="faint">{t.createdBy} · {fmtTime(t.createdAt)}</td>
              {isOwner && <td className="acts"><button className="btn ghost sm danger" onClick={() => setRevoking(t)}>吊销</button></td>}</tr>))}</tbody></table>
      )}
      {creating && <Modal title="创建访问令牌" onClose={() => setCreating(false)} footer={<><button className="btn" onClick={() => setCreating(false)}>取消</button>
        <button className="btn primary" disabled={busy || !f.name} onClick={() => run(() => post<Token>(`/api/apps/${enc(app)}/tokens`, f)).then(t => { setCreating(false); setCreated(t!); setF({ name: '', scope: 'client', env: '' }); list.reload() }).catch(() => {})}>创建</button></>}>
        <label className="field"><span>名称</span><input className="input" autoFocus placeholder="order-service 生产实例" value={f.name} onChange={e => setF({ ...f, name: e.target.value })} /></label>
        <label className="field"><span>权限</span><select className="select" value={f.scope} onChange={e => setF({ ...f, scope: e.target.value })}>{Object.entries(scopeName).map(([k, v]) => <option key={k} value={k}>{v}</option>)}</select></label>
        <label className="field"><span>限定环境</span><select className="select" value={f.env} onChange={e => setF({ ...f, env: e.target.value })}><option value="">所有环境</option>{envs.data?.map(e => <option key={e.name} value={e.name}>{e.name}</option>)}</select><span className="hint">建议生产令牌只授权 PRO，测试环境泄露的令牌拿不到生产配置。</span></label>
      </Modal>}
      {created && <Modal title="令牌已创建" onClose={() => setCreated(null)} footer={<button className="btn primary" onClick={() => setCreated(null)}>我已保存</button>}>
        <div className="banner amber">这是唯一一次显示完整令牌，请立即复制保存。</div>
        <div className="row"><code className="input mono" style={{ userSelect: 'all', overflow: 'auto', whiteSpace: 'nowrap' }}>{created.token}</code><button className="btn" onClick={() => copy(created.token!, toast)}><Icon name="copy" />复制</button></div>
      </Modal>}
      {revoking && <Confirm title={`吊销令牌 ${revoking.name}？`} danger okText="吊销" body="使用这个令牌的客户端和系统会立刻失去访问权限。" onOk={() => run(() => del(`/api/apps/${enc(app)}/tokens/${revoking.id}`), '令牌已吊销').then(list.reload)} onClose={() => setRevoking(null)} />}
    </div>
  )
}

function Webhooks({ app, isOwner }: { app: string; isOwner: boolean }) {
  const list = useLoad(() => get<Webhook[]>(`/api/apps/${enc(app)}/webhooks`), [app])
  const [url, setUrl] = useState('')
  const [secret, setSecret] = useState('')
  const { busy, run } = useAction()
  const toast = useToast()
  return (
    <div>
      <div className="card-b faint" style={{ fontSize: 13 }}>每次发布、灰度、回滚后，Dbollo 会向这些地址 POST 一条 JSON，并用 HMAC-SHA256 签名放在 <code>X-Dbollo-Signature</code> 头里，收不到 2xx 会在 1 秒到 30 分钟之间逐级重试，最多投递 7 次，每次带同一个 <code>X-Dbollo-Delivery</code>。可以对接钉钉、飞书机器人的中转服务或 CI。</div>
      {isOwner && <div className="row card-b" style={{ paddingTop: 0 }}>
        <input className="input mono" placeholder="https://hooks.example.com/dbollo" value={url} onChange={e => setUrl(e.target.value)} />
        <button className="btn primary" disabled={!url || busy} onClick={() => run(() => post<Webhook>(`/api/apps/${enc(app)}/webhooks`, { url }), 'Webhook 已添加').then(w => { setUrl(''); setSecret(w?.secret || ''); list.reload() }).catch(() => {})}>添加</button>
      </div>}
      {secret && <div className="card-b" style={{ paddingTop: 0 }}><div className="banner amber" style={{ marginBottom: 0 }}>签名密钥（只显示一次）：<code className="mono" style={{ userSelect: 'all' }}>{secret}</code><div className="actions"><button className="btn sm" onClick={() => copy(secret, toast)}>复制</button></div></div></div>}
      {list.data && !list.data.length ? <Empty icon="🪝" title="还没有 Webhook" /> : (
        <table className="tbl"><thead><tr><th>地址</th><th>最近一次投递</th><th>创建</th>{isOwner && <th />}</tr></thead>
          <tbody>{list.data?.map(w => (
            <tr key={w.id}><td className="mono">{w.url}</td><td>{(b => b ? <span className={'badge ' + b.tone} title={w.lastStatus}>{b.text}</span> : <span className="faint">尚未触发</span>)(lastStatusBadge(w.lastStatus))}</td><td className="faint">{fmtTime(w.createdAt)}</td>
              {isOwner && <td className="acts"><button className="btn ghost sm danger" onClick={() => run(() => del(`/api/apps/${enc(app)}/webhooks/${w.id}`), '已删除').then(list.reload)}>删除</button></td>}</tr>))}</tbody></table>
      )}
      {list.data && list.data.length > 0 && <WebhookDeliveries app={app} hooks={list.data} isOwner={isOwner} />}
    </div>
  )
}

function Access({ app }: { app: string }) {
  const [origin, setOrigin] = useState('')
  useEffect(() => setOrigin(window.location.origin), [])
  const toast = useToast()
  const blocks: [string, string][] = [
    ['Go SDK（实时推送 + 本地缓存兜底）', `// go get github.com/Chenfyuan/dbollo/server/sdk/dbollo
client, err := dbollo.New(dbollo.Options{
    Server:     "${origin}",
    App:        "${app}",
    Env:        "PRO",
    Namespaces: []string{"application"},
    Token:      os.Getenv("DBOLLO_TOKEN"), // 读取敏感配置时需要
    CacheDir:   "/var/cache/dbollo",
})
port := client.Get("application", "server.port")
client.OnChange(func(e dbollo.ChangeEvent) { log.Println("配置已更新", e.Changes) })`],
    ['HTTP 拉取（任何语言）', `curl -s ${origin}/v1/configs/${app}/PRO/default/application
# 直接拿 properties / json / yaml 原文
curl -s ${origin}/v1/configs/${app}/PRO/default/application/raw`],
    ['订阅变更：SSE（推荐）', `curl -N "${origin}/v1/watch?app=${app}&env=PRO&ns=application:0"
# 每次发布都会收到一条 event: change`],
    ['订阅变更：长轮询（兼容 Apollo 风格客户端）', `curl -s "${origin}/v1/notifications?app=${app}&env=PRO&ns=application:<当前 releaseId>&timeout=60"
# 有变化立即返回 200，60 秒无变化返回 304`],
    ['Open API（CI 改配置并发布）', `TOKEN=dbk_...   # 权限选「Open API 读写与发布」
curl -X PUT -H "Authorization: Bearer $TOKEN" -d '{"value":"200"}' \\
  ${origin}/api/apps/${app}/envs/FAT/clusters/default/namespaces/application/items/pool.size
curl -X POST -H "Authorization: Bearer $TOKEN" -d '{"title":"CI 自动发布"}' \\
  ${origin}/api/apps/${app}/envs/FAT/clusters/default/namespaces/application/publish`],
  ]
  return (
    <div className="card-b" style={{ display: 'grid', gap: 18 }}>
      {blocks.map(([t, c]) => (
        <div key={t}><div className="row" style={{ marginBottom: 8 }}><h3>{t}</h3><button className="btn ghost sm" style={{ marginLeft: 'auto' }} onClick={() => copy(c, toast)}><Icon name="copy" size={13} />复制</button></div><pre className="code-block">{c}</pre></div>
      ))}
    </div>
  )
}
