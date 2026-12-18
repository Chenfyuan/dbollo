import { useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { ApiError, Change, del, enc, Gate, get, GrayRules, Instance, Issue, Item, nsPath, Override, post, PublishResult, put, Release, Scope, State } from '../api'
import { useSession } from '../App'
import { Confirm, copy, DiffView, Empty, fmtTime, Icon, Issues, kindName, Modal, timeAgo, useAction, useLoad, useToast } from '../ui'

type Tab = 'items' | 'history' | 'gray' | 'instances' | 'settings'

export default function NamespacePanel({ scope, onNamespaceChanged }: { scope: Scope; onNamespaceChanged: () => void }) {
  const base = nsPath(scope)
  const st = useLoad(() => get<State>(base), [base])
  const [tab, setTab] = useState<Tab>('items')
  const [publishing, setPublishing] = useState(false)
  const [discarding, setDiscarding] = useState(false)
  const { refreshCounts } = useSession()
  const { run } = useAction()
  const s = st.data
  if (st.error) return <div className="card"><Empty icon="⚠️" title={st.error} /></div>
  if (!s) return <div className="card" style={{ minHeight: 320 }} />
  const canEdit = s.role === 'owner' || s.role === 'editor'
  const isDoc = s.namespace.format !== 'properties'
  const reload = () => { st.reload(); refreshCounts() }

  return (
    <div>
      {s.pendingRequest && (
        <div className="banner amber"><Icon name="check" />
          <div><b>{s.pendingRequest.author}</b> 提交了发布申请「{s.pendingRequest.title || '未命名'}」，正在等待审批。</div>
          <div className="actions"><Link className="btn sm" to={`/requests?id=${s.pendingRequest.id}`}>查看申请</Link></div>
        </div>
      )}
      {s.gray && (
        <div className="banner amber"><Icon name="gray" />
          <div>灰度中：<b>v{s.gray.version}</b> 正在对 <b>{grayText(s.gray.rules)}</b> 生效，已命中 {s.gray.instances} 个实例。</div>
          <div className="actions"><button className="btn sm" onClick={() => setTab('gray')}>管理灰度</button></div>
        </div>
      )}
      {s.schedule && <ScheduleBanner s={s} onChanged={reload} />}
      {s.gate && !s.gate.open && <div className={'banner ' + (s.gate.kind === 'freeze' ? 'red' : 'amber')}><Icon name="lock" /><div>{gateText(s.gate)}</div></div>}
      {s.link && <div className="banner indigo"><Icon name="copy" />
        <div>继承 <Link to={`/apps/${enc(s.link.app)}?env=${enc(scope.env)}&ns=${enc(scope.namespace)}`}><b>{s.link.app}</b></Link> 的公共配置{s.link.head ? ` v${s.link.head.version}` : '（还没有发布）'}。这里只写要覆盖的配置，没写的一直跟随公共配置。</div></div>}
      {s.fallback && <div className="banner blue"><Icon name="server" />集群 <b>{scope.cluster}</b> 还没有发布过这个命名空间，客户端当前读取的是 default 集群的配置。</div>}

      <div className="card">
        <div className="card-h" style={{ alignItems: 'flex-start', padding: '16px 18px' }}>
          <div className="grow">
            <div className="row" style={{ gap: 8 }}>
              <h2 className="mono" style={{ fontSize: 16 }}>{scope.namespace}</h2>
              <span className="badge">{s.namespace.format}</span>
              {s.namespace.public && <span className="badge blue">公共</span>}
              {s.namespace.linkApp && <span className="badge indigo">关联 {s.namespace.linkApp}</span>}
              {s.namespace.schema && <span className="badge blue">Schema 校验</span>}
              {s.namespace.requireApproval && <span className="badge indigo">发布需审批</span>}
              {s.envProtected && <span className="badge amber">受保护环境</span>}
            </div>
            <div className="meta" style={{ marginTop: 8 }}>
              <span>线上版本 <b className="mono">{s.head ? 'v' + s.head.version : '未发布'}</b></span>
              {s.head && <span>由 {s.head.createdBy} 发布于 {timeAgo(s.head.createdAt)}</span>}
              <span><b>{s.instances}</b> 个实例在线</span>
              <span>{s.releases} 次发布</span>
              {s.namespace.public && <span title={(s.consumers || []).join('、')}><b>{s.consumers?.length || 0}</b> 个应用关联</span>}
            </div>
            {s.namespace.description && <div className="faint" style={{ marginTop: 4, fontSize: 13 }}>{s.namespace.description}</div>}
          </div>
          {canEdit && (
            <div className="actions">
              {s.changes.length > 0 && <button className="btn" onClick={() => setDiscarding(true)}><Icon name="undo" />放弃修改</button>}
              <button className="btn primary" disabled={!s.changes.length || !!s.pendingRequest} onClick={() => setPublishing(true)}>
                <Icon name="rocket" />{s.namespace.requireApproval ? '提交发布申请' : '发布'}{s.changes.length > 0 && ` (${s.changes.length})`}
              </button>
            </div>
          )}
        </div>
        <div className="tabs" style={{ padding: '0 10px' }}>
          {([['items', '配置', 'list'], ['history', '发布历史', 'history'], ['gray', '灰度', 'gray'], ['instances', '实例', 'server'], ['settings', '设置', 'settings']] as const).map(([k, l, i]) => (
            <button key={k} className={tab === k ? 'on' : ''} onClick={() => setTab(k)}><Icon name={i} size={14} />{l}{k === 'gray' && s.gray && <span className="dot" style={{ color: 'var(--amber)' }} />}</button>
          ))}
        </div>
        <div>
          {tab === 'items' && (isDoc ? <DocEditor s={s} base={base} canEdit={canEdit} onSaved={reload} /> : <ItemsTable s={s} base={base} canEdit={canEdit} onChanged={reload} />)}
          {tab === 'history' && <History s={s} base={base} canEdit={canEdit} onRolledBack={reload} />}
          {tab === 'gray' && <GrayPanel s={s} base={base} canEdit={canEdit} onChanged={reload} />}
          {tab === 'instances' && <Instances base={base} />}
          {tab === 'settings' && <Settings s={s} onChanged={() => { reload(); onNamespaceChanged() }} />}
        </div>
      </div>
      {publishing && <PublishModal s={s} base={base} onClose={() => setPublishing(false)} onDone={reload} />}
      {discarding && <Confirm title="放弃所有未发布的修改？" body={`草稿会恢复到线上版本 ${s.head ? 'v' + s.head.version : '（空）'}，这 ${s.changes.length} 处修改会丢失。`} danger okText="放弃修改"
        onOk={() => run(() => post(base + '/discard'), '已恢复为线上版本').then(reload)} onClose={() => setDiscarding(false)} />}
    </div>
  )
}

export function grayText(r: GrayRules) {
  const parts: string[] = []
  if (r.percent) parts.push(`${r.percent}% 的实例`)
  if (r.ips?.length) parts.push(`IP ${r.ips.join('、')}`)
  if (r.labels?.length) parts.push(`标签 ${r.labels.join('、')}`)
  return parts.join(' 或 ')
}

// ---------- properties table ----------
function ItemsTable({ s, base, canEdit, onChanged }: { s: State; base: string; canEdit: boolean; onChanged: () => void }) {
  const [editing, setEditing] = useState<Item | 'new' | null>(null)
  const [textMode, setTextMode] = useState(false)
  const [filter, setFilter] = useState('')
  const [revealed, setRevealed] = useState<Record<string, string>>({})
  const [deleting, setDeleting] = useState<string | null>(null)
  const { run } = useAction()
  const changeOf = useMemo(() => Object.fromEntries(s.changes.map(c => [c.key, c])), [s.changes])
  const deleted = s.changes.filter(c => c.type === 'deleted')
  const match = (i: Item) => !filter || (i.key + ' ' + (i.secret ? '' : i.value) + ' ' + i.comment).toLowerCase().includes(filter.toLowerCase())
  const items = s.items.filter(match)
  const pubKeys = new Set((s.link?.items || []).map(i => i.key))
  const inherited = (s.link?.items || []).filter(i => !s.items.some(o => o.key === i.key) && match(i))
  const reveal = async (k: string) => {
    if (revealed[k] !== undefined) { const r = { ...revealed }; delete r[k]; setRevealed(r); return }
    const v = await run(() => post<{ value: string }>(`${base}/items/${enc(k)}/reveal`))
    if (v) setRevealed({ ...revealed, [k]: v.value })
  }
  if (textMode) return <PropsText base={base} s={s} onDone={() => { setTextMode(false); onChanged() }} onCancel={() => setTextMode(false)} />
  return (
    <>
      <div className="row" style={{ padding: '12px 14px' }}>
        <input className="input" style={{ maxWidth: 280 }} placeholder="筛选 key、值或备注…" value={filter} onChange={e => setFilter(e.target.value)} />
        <span className="faint" style={{ fontSize: 13 }}>{s.items.length} 项{s.changes.length > 0 && <>，<span style={{ color: 'var(--amber)' }}>{s.changes.length} 处未发布</span></>}</span>
        {canEdit && <div className="row" style={{ marginLeft: 'auto', gap: 8 }}>
          <button className="btn" onClick={() => setTextMode(true)}><Icon name="code" />文本编辑</button>
          <button className="btn primary" onClick={() => setEditing('new')}><Icon name="plus" />新增配置</button>
        </div>}
      </div>
      <Issues issues={s.issues} />
      {s.items.length === 0 && !deleted.length && !inherited.length ? (
        <Empty icon="📝" title="还没有配置">{canEdit ? '点击「新增配置」添加第一项，或用文本编辑一次粘贴多行 properties。' : ''}</Empty>
      ) : (
        <table className="tbl">
          <thead><tr><th style={{ width: '28%' }}>Key</th><th>Value</th><th style={{ width: '18%' }}>备注</th><th style={{ width: 130 }}>最后修改</th>{canEdit && <th />}</tr></thead>
          <tbody>
            {items.map(i => {
              const c = changeOf[i.key]
              return (
                <tr key={i.key} className={c ? 'row-' + c.type : ''}>
                  <td><div className="key">{i.key}</div>{c && <span className={'badge ' + (c.type === 'added' ? 'green' : 'amber')} style={{ marginTop: 4 }}>{c.type === 'added' ? '新增' : '已修改'}</span>}
                    {pubKeys.has(i.key) && <span className="badge indigo" style={{ marginTop: 4, marginLeft: c ? 4 : 0 }} title="覆盖了公共配置里的同名项">覆盖</span>}</td>
                  <td>
                    {i.secret ? (
                      <div className="row" style={{ gap: 6 }}>
                        <Icon name="lock" size={13} />
                        {revealed[i.key] !== undefined ? <span className="val">{revealed[i.key]}</span> : <span className="secret-val">••••••</span>}
                        {canEdit && <button className="btn ghost sm" onClick={() => reveal(i.key)} title="查看会记入审计日志"><Icon name="eye" size={13} />{revealed[i.key] !== undefined ? '隐藏' : '查看'}</button>}
                      </div>
                    ) : <div className="val">{i.value || <span className="faint">（空字符串）</span>}</div>}
                    {c?.type === 'modified' && !i.secret && <div className="faint mono" style={{ fontSize: 12, marginTop: 3 }}>线上：<del>{c.old}</del></div>}
                  </td>
                  <td className="muted" style={{ fontSize: 13 }}>{i.comment}</td>
                  <td className="faint" style={{ fontSize: 12.5 }}>{i.updatedBy}<br />{timeAgo(i.updatedAt)}</td>
                  {canEdit && <td className="acts">
                    <button className="btn ghost icon" title="编辑" onClick={() => setEditing(i)}><Icon name="edit" size={15} /></button>
                    <button className="btn ghost icon" title="删除" onClick={() => setDeleting(i.key)}><Icon name="trash" size={15} /></button>
                  </td>}
                </tr>
              )
            })}
            {inherited.map(i => (
              <tr key={'p-' + i.key} className="inherited">
                <td><div className="key">{i.key}</div><span className="badge" style={{ marginTop: 4 }} title={`来自 ${s.link?.app} 的公共配置`}>继承</span></td>
                <td>{i.secret ? <div className="row" style={{ gap: 6 }}><Icon name="lock" size={13} /><span className="secret-val">••••••</span></div> : <div className="val">{i.value || <span className="faint">（空字符串）</span>}</div>}</td>
                <td style={{ fontSize: 13 }}>{i.comment}</td>
                <td style={{ fontSize: 12.5 }}>{s.link?.app}</td>
                {canEdit && <td className="acts"><button className="btn ghost sm" title="在本应用写一个同名配置，发布后覆盖公共值" onClick={() => setEditing({ ...i, value: i.secret ? '' : i.value, comment: '', updatedBy: '', updatedAt: '', inherit: true } as any)}><Icon name="edit" size={13} />覆盖</button></td>}
              </tr>
            ))}
            {deleted.map(d => (
              <tr key={'d-' + d.key} style={{ background: '#fef2f2' }}>
                <td><div className="key" style={{ textDecoration: 'line-through', color: 'var(--red)' }}>{d.key}</div><span className="badge red" style={{ marginTop: 4 }}>待删除</span></td>
                <td><div className="val faint"><del>{d.old}</del></div></td><td /><td className="faint" style={{ fontSize: 12.5 }}>发布后生效</td>
                {canEdit && <td className="acts"><button className="btn ghost sm" onClick={() => run(() => put(`${base}/items/${enc(d.key)}`, { value: d.old, secret: d.secret }), '已恢复').then(onChanged)} disabled={d.secret}><Icon name="undo" size={13} />恢复</button></td>}
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {editing && <ItemModal base={base} item={editing === 'new' ? null : editing} override={editing !== 'new' && (editing as any).inherit} onClose={() => setEditing(null)} onSaved={onChanged} />}
      {deleting && <Confirm title={`删除 ${deleting}？`} body="删除会先进入草稿，发布后客户端才会看不到这个 key。" danger okText="删除"
        onOk={() => run(() => del(`${base}/items/${enc(deleting)}`)).then(onChanged)} onClose={() => setDeleting(null)} />}
    </>
  )
}

function ItemModal({ base, item, override, onClose, onSaved }: { base: string; item: Item | null; override?: boolean; onClose: () => void; onSaved: () => void }) {
  const [key, setKey] = useState(item?.key || '')
  const [value, setValue] = useState(item && !item.secret ? item.value : '')
  const [comment, setComment] = useState(item?.comment || '')
  const [secret, setSecret] = useState(item?.secret || false)
  const [err, setErr] = useState('')
  const { busy, run } = useAction()
  const keepSecret = !override && !!item?.secret && secret && value === ''
  const save = async () => {
    setErr('')
    try {
      await run(() => put(`${base}/items/${enc(key)}`, { value: keepSecret ? null : value, comment, secret }), item ? '已保存到草稿' : '已添加到草稿')
      onSaved(); onClose()
    } catch (e) { if (e instanceof ApiError) setErr(e.message) }
  }
  return (
    <Modal title={override ? '覆盖公共配置' : item ? '编辑配置' : '新增配置'} onClose={onClose} footer={<><button className="btn" onClick={onClose}>取消</button><button className="btn primary" disabled={busy || !key} onClick={save}>保存到草稿</button></>}>
      <label className="field"><span>Key</span><input className="input mono" autoFocus={!item} disabled={!!item} value={key} onChange={e => setKey(e.target.value.trim())} placeholder="spring.datasource.url" /></label>
      <label className="field"><span>Value</span>
        <textarea className="textarea" style={{ minHeight: 90 }} autoFocus={!!item} value={value} onChange={e => setValue(e.target.value)} placeholder={item?.secret && !override ? '留空则保持原值不变' : ''} />
      </label>
      <label className="field"><span>备注</span><input className="input" value={comment} onChange={e => setComment(e.target.value)} placeholder="这个配置的用途，方便同事理解" /></label>
      <label className="check"><input type="checkbox" checked={secret} onChange={e => setSecret(e.target.checked)} /><span><b>敏感配置</b> <span className="muted">· 加密存储，控制台默认隐藏，只下发给带 token 的客户端</span></span></label>
      {err && <div className="banner red" style={{ marginTop: 14, marginBottom: 0 }}>{err}</div>}
      <p className="faint" style={{ fontSize: 12.5, marginBottom: 0 }}>修改先保存在草稿里，点击「发布」后才会推送给客户端。</p>
    </Modal>
  )
}

function PropsText({ base, s, onDone, onCancel }: { base: string; s: State; onDone: () => void; onCancel: () => void }) {
  const initial = useMemo(() => s.items.map(i => (i.comment ? `# ${i.comment}\n` : '') + `${i.key} = ${i.secret ? '••••••' : i.value.replace(/\n/g, '\\n')}`).join('\n') + '\n', [s.items])
  const [text, setText] = useState(initial)
  const { busy, run } = useAction()
  const [issues, setIssues] = useState<Issue[]>([])
  return (
    <div style={{ padding: 14 }}>
      <div className="banner blue" style={{ marginBottom: 10 }}>按 properties 语法编辑全部配置。保存时会和草稿对比：删掉的行会删除，敏感配置保留 •••••• 即不改动。</div>
      <textarea className="textarea" style={{ minHeight: 360 }} value={text} onChange={e => setText(e.target.value)} spellCheck={false} />
      <Issues issues={issues} />
      <div className="row" style={{ justifyContent: 'flex-end', marginTop: 10 }}>
        <button className="btn" onClick={onCancel}>取消</button>
        <button className="btn primary" disabled={busy} onClick={() => run(() => put(base + '/text', { text }), '已保存到草稿').then(onDone).catch(e => e instanceof ApiError && setIssues(e.issues.length ? e.issues : [{ path: '', message: e.message }]))}>保存到草稿</button>
      </div>
    </div>
  )
}

// ---------- json / yaml / text ----------
function DocEditor({ s, base, canEdit, onSaved }: { s: State; base: string; canEdit: boolean; onSaved: () => void }) {
  const current = s.items.find(i => i.key === 'content')?.value ?? ''
  const [text, setText] = useState(current)
  const [issues, setIssues] = useState<Issue[]>([])
  const { busy, run } = useAction()
  useEffect(() => setText(current), [current])
  const dirty = text !== current
  const check = async (t: string) => {
    const r = await post<{ issues: Issue[] }>('/api/schema/check', { format: s.namespace.format, schema: s.namespace.schema, content: t }).catch(() => ({ issues: [] }))
    setIssues(r.issues)
  }
  useEffect(() => { const h = setTimeout(() => check(text), 400); return () => clearTimeout(h) }, [text]) // eslint-disable-line
  return (
    <div style={{ padding: 14 }}>
      <textarea className="textarea" style={{ minHeight: 380 }} value={text} readOnly={!canEdit} onChange={e => setText(e.target.value)} spellCheck={false}
        placeholder={s.namespace.format === 'json' ? '{\n  "key": "value"\n}' : s.namespace.format === 'yaml' ? 'key: value' : ''} />
      <div className="row" style={{ marginTop: 10 }}>
        {issues.length ? <span style={{ color: 'var(--red)', fontSize: 13 }}>⚠ {issues.length} 个问题</span> : <span style={{ color: 'var(--green)', fontSize: 13 }}>✓ {s.namespace.format === 'text' ? '文本' : '语法' + (s.namespace.schema ? '和 Schema ' : '')}检查通过</span>}
        {canEdit && <div className="row" style={{ marginLeft: 'auto', gap: 8 }}>
          {dirty && <button className="btn" onClick={() => setText(current)}>撤销编辑</button>}
          <button className="btn primary" disabled={!dirty || busy} onClick={() => run(() => put(`${base}/items/content`, { value: text }), '已保存到草稿').then(onSaved)}>保存到草稿</button>
        </div>}
      </div>
      {issues.length > 0 && <div style={{ marginTop: 10 }}><Issues issues={issues} /></div>}
      {s.link && (
        <details style={{ marginTop: 14 }} open={!current}>
          <summary className="faint" style={{ cursor: 'pointer', fontSize: 13 }}>公共配置（来自 {s.link.app}{s.link.head ? ` v${s.link.head.version}` : ''}）</summary>
          <p className="faint" style={{ fontSize: 12.5 }}>{s.namespace.format === 'text' ? '这里写了内容就整篇替换公共内容，留空则直接使用公共内容。' : '这里只写要覆盖的字段。发布后和公共配置深度合并：对象逐层合并，数组和普通值整体替换。'}</p>
          <pre className="code-block" style={{ maxHeight: 280 }}>{s.link.items.find(i => i.key === 'content')?.value || ' '}</pre>
        </details>
      )}
    </div>
  )
}

// ---------- release controls ----------
export function gateText(g: Gate) {
  const next = g.nextOpen ? `，下一个发布窗口从 ${fmtTime(g.nextOpen)} 开始` : ''
  return (g.message || '当前不能发布') + next + (g.canOverride ? '。你可以填写原因后紧急发布。' : '。')
}

// EmergencyFields shows the override switch when the gate is closed and the
// current user is allowed to bypass it.
export function EmergencyFields({ gate, value, onChange }: { gate?: Gate | null; value: Override; onChange: (o: Override) => void }) {
  if (!gate || gate.open) return null
  return (
    <div className={'banner ' + (gate.kind === 'freeze' ? 'red' : 'amber')} style={{ display: 'block' }}>
      <div>{gateText(gate)}</div>
      {gate.canOverride && <>
        <label className="check" style={{ marginTop: 10 }}><input type="checkbox" checked={!!value.emergency} onChange={e => onChange({ ...value, emergency: e.target.checked })} /><b>紧急发布</b></label>
        {value.emergency && <input className="input" style={{ marginTop: 8 }} placeholder="紧急发布原因（必填，会写进发布说明和审计日志）" value={value.emergencyReason || ''} onChange={e => onChange({ ...value, emergencyReason: e.target.value })} />}
      </>}
    </div>
  )
}
const gateBlocks = (g: Gate | null | undefined, o: Override) => !!g && !g.open && !(o.emergency && o.emergencyReason?.trim())

export function GrayStrategy({ value, onChange, version }: { value: string; onChange: (v: string) => void; version: number }) {
  return (
    <div className="field"><span>当前有进行中的灰度 v{version}，全量发布后灰度怎么处理？</span>
      <div className="radio-row">
        <label className="check"><input type="radio" name="gs" checked={value === 'end'} onChange={() => onChange('end')} /><span><b>结束灰度</b> <span className="muted">· 所有实例都拿到这次发布的内容，灰度版本保留在历史里</span></span></label>
        <label className="check"><input type="radio" name="gs" checked={value === 'keep'} onChange={() => onChange('keep')} /><span><b>保留灰度</b> <span className="muted">· 灰度实例继续用灰度版本，其他实例拿到这次发布的内容</span></span></label>
      </div>
    </div>
  )
}

function ScheduleBanner({ s, onChanged }: { s: State; onChanged: () => void }) {
  const sc = s.schedule!
  const [cancel, setCancel] = useState(false)
  const { run } = useAction()
  return (
    <div className="banner blue"><Icon name="history" />
      <div>定时发布「{sc.title || '未命名'}」将在 <b>{fmtTime(sc.runAt)}</b> 执行，由 {sc.createdBy} 创建。之后再改草稿不会影响这次发布的内容。</div>
      {sc.canCancel && <div className="actions"><button className="btn sm" onClick={() => setCancel(true)}>取消定时发布</button></div>}
      {cancel && <Confirm title="取消这次定时发布？" body="草稿保持不变，你可以稍后重新发布。" okText="取消定时发布" danger
        onOk={() => run(() => post(`/api/schedules/${sc.id}/cancel`), '定时发布已取消').then(onChanged)} onClose={() => setCancel(false)} />}
    </div>
  )
}

function toLocalInput(d: Date) {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`
}

// ---------- publish ----------
function PublishModal({ s, base, onClose, onDone }: { s: State; base: string; onClose: () => void; onDone: () => void }) {
  const [title, setTitle] = useState('')
  const [comment, setComment] = useState('')
  const [gray, setGray] = useState(false)
  const [rules, setRules] = useState<GrayRules>({ percent: 10, ips: [], labels: [] })
  const [when, setWhen] = useState<'now' | 'later'>('now')
  const [at, setAt] = useState(() => toLocalInput(new Date(Date.now() + 3600e3)))
  const [strategy, setStrategy] = useState('')
  const [ov, setOv] = useState<Override>({})
  const [gate, setGate] = useState<Gate | null | undefined>(s.gate)
  const [issues, setIssues] = useState<Issue[]>(s.issues)
  const [err, setErr] = useState('')
  const { busy, run } = useAction()
  const toast = useToast()
  const approval = s.namespace.requireApproval
  const submit = async () => {
    setErr('')
    try {
      const later = when === 'later'
      const r = await run(() => post<PublishResult>(base + '/publish', {
        title, comment, gray: gray ? rules : undefined,
        grayStrategy: s.gray && !gray ? strategy : undefined,
        scheduleAt: later ? new Date(at).toISOString() : undefined,
        ...(later ? {} : ov),
      }))
      if (r?.request) toast(later ? '已提交发布申请，批准后会按时发布' : '已提交发布申请，等待负责人审批')
      else if (r?.schedule) toast(`已安排在 ${fmtTime(r.schedule.runAt)} 发布`)
      else toast(gray ? `灰度发布 v${r?.release?.version} 已生效` : `已发布 v${r?.release?.version}`)
      onDone(); onClose()
    } catch (e) {
      if (e instanceof ApiError) { if (e.gate) setGate(e.gate); else if (e.issues.length) setIssues(e.issues); else setErr(e.message) }
    }
  }
  const later = when === 'later'
  const blocked = (!later && gateBlocks(gate, ov)) || (!!s.gray && !gray && !strategy) || (later && !at)
  return (
    <Modal wide title={approval ? '提交发布申请' : '发布配置'} onClose={onClose} footer={<>
      <span className="faint" style={{ marginRight: 'auto', fontSize: 13 }}>{s.scope.env} / {s.scope.cluster} / {s.scope.namespace}</span>
      <button className="btn" onClick={onClose}>取消</button>
      <button className="btn primary" disabled={busy || issues.length > 0 || blocked} onClick={submit}><Icon name="rocket" />{approval ? '提交申请' : later ? '定时发布' : gray ? '灰度发布' : ov.emergency ? '紧急发布' : '发布'}</button>
    </>}>
      {s.envProtected && <div className="banner amber">这是受保护环境 <b>{s.scope.env}</b>，发布前请再确认一次改动。</div>}
      {approval && <div className="banner indigo">这个命名空间的发布需要另一位负责人审批，提交后改动会锁定在申请里。</div>}
      <div className="row" style={{ alignItems: 'flex-start', gap: 14 }}>
        <label className="field grow"><span>发布标题</span><input className="input" autoFocus placeholder={`例如：调大连接池（${s.changes.length} 处改动）`} value={title} onChange={e => setTitle(e.target.value)} /></label>
        <label className="field grow"><span>说明</span><input className="input" placeholder="可选" value={comment} onChange={e => setComment(e.target.value)} /></label>
      </div>
      <div className="field"><span>发布时间</span>
        <div className="row" style={{ gap: 10 }}>
          <div className="seg">
            <button type="button" className={!later ? 'on' : ''} onClick={() => setWhen('now')}>立即</button>
            <button type="button" className={later ? 'on' : ''} onClick={() => setWhen('later')} disabled={!!s.schedule && !approval}>定时</button>
          </div>
          {later && <input type="datetime-local" className="input" style={{ width: 'auto' }} value={at} onChange={e => setAt(e.target.value)} />}
        </div>
        <span className="hint">{later ? `按你电脑的时区计算。到点时发布的是现在这份改动${approval ? '（批准后才会排期）' : ''}；如果到点前有人发布过，这次定时发布会自动作废，不会覆盖别人的改动。` : s.schedule && !approval ? '已有一个定时发布在排队，取消后才能再定时。' : '确认后立即推送给客户端。'}</span>
      </div>
      {!later && <EmergencyFields gate={gate} value={ov} onChange={setOv} />}
      {later && gate && !gate.open && <div className="faint" style={{ fontSize: 12.5, marginBottom: 10 }}>{gateText(gate)} 定时发布会检查到点那一刻是否允许发布。</div>}
      {s.gray && !gray && <GrayStrategy value={strategy} onChange={setStrategy} version={s.gray.version} />}
      <div className="field"><span>本次改动（{s.changes.length}）</span><DiffView changes={s.changes} /></div>
      <Issues issues={issues} />
      {err && <div className="banner red">{err}</div>}
      <div className="card" style={{ marginTop: 14, boxShadow: 'none' }}>
        <div className="card-b" style={{ padding: 14 }}>
          <label className="check"><input type="checkbox" checked={gray} onChange={e => setGray(e.target.checked)} disabled={!!s.gray} /><b>灰度发布</b><span className="muted">· 先让一部分实例拿到新配置，观察没问题再全量</span></label>
          {s.gray && <div className="faint" style={{ fontSize: 12.5, marginTop: 6 }}>当前已有灰度在进行，需要先全量或撤销。</div>}
          {gray && <div style={{ marginTop: 14 }}><GrayRulesEditor rules={rules} onChange={setRules} /></div>}
        </div>
      </div>
    </Modal>
  )
}

function GrayRulesEditor({ rules, onChange }: { rules: GrayRules; onChange: (r: GrayRules) => void }) {
  const [ip, setIp] = useState('')
  const [label, setLabel] = useState('')
  const add = (k: 'ips' | 'labels', v: string, clear: () => void) => { v = v.trim(); if (v && !rules[k].includes(v)) onChange({ ...rules, [k]: [...rules[k], v] }); clear() }
  return (
    <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr 1fr', gap: 18 }}>
      <div className="field" style={{ margin: 0 }}><span>按比例 <b style={{ color: 'var(--text)' }}>{rules.percent}%</b></span>
        <input type="range" className="range" min={0} max={100} step={1} value={rules.percent} onChange={e => onChange({ ...rules, percent: +e.target.value })} />
        <span className="hint">按实例 ID 稳定分桶，同一实例不会来回切换</span></div>
      <div className="field" style={{ margin: 0 }}><span>指定 IP / 网段</span>
        <input className="input mono" placeholder="10.0.1.12 或 10.0.0.0/16，回车添加" value={ip} onChange={e => setIp(e.target.value)} onKeyDown={e => { if (e.key === 'Enter') { e.preventDefault(); add('ips', ip, () => setIp('')) } }} />
        <div className="chips">{rules.ips.map(x => <span key={x} className="chip">{x}<button onClick={() => onChange({ ...rules, ips: rules.ips.filter(y => y !== x) })}>×</button></span>)}</div></div>
      <div className="field" style={{ margin: 0 }}><span>实例标签</span>
        <input className="input mono" placeholder="canary，回车添加" value={label} onChange={e => setLabel(e.target.value)} onKeyDown={e => { if (e.key === 'Enter') { e.preventDefault(); add('labels', label, () => setLabel('')) } }} />
        <div className="chips">{rules.labels.map(x => <span key={x} className="chip">{x}<button onClick={() => onChange({ ...rules, labels: rules.labels.filter(y => y !== x) })}>×</button></span>)}</div></div>
    </div>
  )
}

// ---------- history ----------
function History({ s, base, canEdit, onRolledBack }: { s: State; base: string; canEdit: boolean; onRolledBack: () => void }) {
  const list = useLoad(() => get<Release[]>(base + '/releases?limit=100'), [base, s.head?.id, s.gray?.id])
  const [open, setOpen] = useState<Release | null>(null)
  const [rollback, setRollback] = useState<Release | null>(null)
  const [cmp, setCmp] = useState<number[]>([])
  const [cmpOpen, setCmpOpen] = useState(false)
  if (!list.data) return <div style={{ minHeight: 200 }} />
  if (!list.data.length) return <Empty icon="🕘" title="还没有发布记录" />
  const toggle = (id: number) => setCmp(c => c.includes(id) ? c.filter(x => x !== id) : [...c.slice(-1), id])
  return (
    <div style={{ padding: '18px 22px' }}>
      <div className="row" style={{ marginBottom: 14 }}>
        <span className="faint" style={{ fontSize: 13 }}>勾选两个版本可以对比；回滚会生成一个新版本，历史不会被改写。</span>
        <button className="btn sm" style={{ marginLeft: 'auto' }} disabled={cmp.length !== 2} onClick={() => setCmpOpen(true)}><Icon name="compare" size={13} />对比所选版本</button>
      </div>
      <div className="tl">
        {list.data.map(r => (
          <div key={r.id} className={'tl-item' + (r.head ? ' head' : '') + (r.kind === 'gray' ? ' gray' : '')}>
            <div className="row" style={{ gap: 10 }}>
              <input type="checkbox" checked={cmp.includes(r.id)} onChange={() => toggle(r.id)} style={{ accentColor: 'var(--accent)' }} />
              <span className="ver">v{r.version}</span>
              <span className={'badge ' + kindName[r.kind][1]}>{kindName[r.kind][0]}</span>
              {r.head && <span className="badge green"><span className="dot" />线上</span>}
              <span style={{ fontWeight: 500 }}>{r.title || <span className="faint">未填写标题</span>}</span>
              <span className="row" style={{ marginLeft: 'auto', gap: 6 }}>
                <button className="btn ghost sm" onClick={() => setOpen(r)}>详情</button>
                {canEdit && !r.head && r.kind !== 'gray' && <button className="btn sm" onClick={() => setRollback(r)}><Icon name="undo" size={13} />回滚到此版本</button>}
              </span>
            </div>
            <div className="faint" style={{ fontSize: 12.5, marginLeft: 26, marginTop: 2 }}>
              {r.createdBy} · {fmtTime(r.createdAt)} · {r.keys} 项 · <span className="mono">{r.checksum}</span>{r.comment && <> · {r.comment}</>}
            </div>
          </div>
        ))}
      </div>
      {open && <ReleaseModal base={base} r={open} onClose={() => setOpen(null)} />}
      {cmpOpen && <CompareModal base={base} ids={[...cmp].sort((a, b) => a - b)} all={list.data} onClose={() => setCmpOpen(false)} />}
      {rollback && <RollbackModal base={base} r={rollback} s={s} onClose={() => setRollback(null)} onDone={() => { onRolledBack(); list.reload() }} />}
    </div>
  )
}

function ReleaseModal({ base, r, onClose }: { base: string; r: Release; onClose: () => void }) {
  const full = useLoad(() => get<Release>(`${base}/releases/${r.id}`), [r.id])
  const diff = useLoad(async () => {
    const list = await get<Release[]>(base + '/releases?limit=100')
    const prev = list.find(x => x.id < r.id && x.kind !== 'gray')
    return get<Change[]>(`${base}/diff?from=${prev ? prev.id : 0}&to=${r.id}`)
  }, [r.id])
  const toast = useToast()
  return (
    <Modal wide title={<>v{r.version} · {r.title || '发布详情'}</>} onClose={onClose}>
      <dl className="kv" style={{ marginBottom: 16 }}>
        <dt>类型</dt><dd><span className={'badge ' + kindName[r.kind][1]}>{kindName[r.kind][0]}</span></dd>
        <dt>发布人</dt><dd>{r.createdBy} · {fmtTime(r.createdAt)}</dd>
        <dt>校验和</dt><dd className="mono">{r.checksum}</dd>
        {r.comment && <><dt>说明</dt><dd>{r.comment}</dd></>}
      </dl>
      <h3 style={{ marginBottom: 8 }}>相对上一版本的改动</h3>
      {diff.data && <DiffView changes={diff.data} />}
      <div className="row" style={{ margin: '18px 0 8px' }}><h3>完整内容</h3><button className="btn ghost sm" style={{ marginLeft: 'auto' }} onClick={() => full.data?.text && copy(full.data.text, toast)}><Icon name="copy" size={13} />复制</button></div>
      <pre className="code-block" style={{ maxHeight: 320 }}>{full.data?.text || ' '}</pre>
    </Modal>
  )
}

function CompareModal({ base, ids, all, onClose }: { base: string; ids: number[]; all: Release[]; onClose: () => void }) {
  const d = useLoad(() => get<Change[]>(`${base}/diff?from=${ids[0]}&to=${ids[1]}`), [ids.join()])
  const v = (id: number) => 'v' + all.find(r => r.id === id)?.version
  return <Modal wide title={`${v(ids[0])} → ${v(ids[1])}`} onClose={onClose}>{d.data && <DiffView changes={d.data} emptyText="两个版本内容相同" />}</Modal>
}

function RollbackModal({ base, r, s, onClose, onDone }: { base: string; r: Release; s: State; onClose: () => void; onDone: () => void }) {
  const head = s.head
  const d = useLoad(() => (head ? get<Change[]>(`${base}/diff?from=${head.id}&to=${r.id}`) : Promise.resolve([])), [r.id])
  const [restore, setRestore] = useState(true)
  const [comment, setComment] = useState('')
  const [strategy, setStrategy] = useState('')
  const [ov, setOv] = useState<Override>({})
  const [gate, setGate] = useState(s.gate)
  const { busy, run } = useAction()
  const blocked = gateBlocks(gate, ov) || (!!s.gray && !strategy)
  return (
    <Modal wide title={`回滚到 v${r.version}`} onClose={onClose} footer={<><button className="btn" onClick={onClose}>取消</button>
      <button className="btn danger solid" disabled={busy || blocked} onClick={() => run(() => post(base + '/rollback', { releaseId: r.id, restoreDraft: restore, comment, grayStrategy: s.gray ? strategy : undefined, ...ov }), `已回滚到 v${r.version}，客户端正在更新`).then(() => { onDone(); onClose() }).catch(e => e instanceof ApiError && e.gate && setGate(e.gate))}><Icon name="undo" />确认回滚</button></>}>
      <p className="muted" style={{ marginTop: 0 }}>会生成一个内容与 v{r.version} 相同的新版本并立即推送给所有实例。线上会发生这些变化：</p>
      {d.data && <DiffView changes={d.data} />}
      <label className="field" style={{ marginTop: 14 }}><span>回滚原因</span><input className="input" value={comment} onChange={e => setComment(e.target.value)} placeholder="例如：v12 导致超时" /></label>
      <label className="check"><input type="checkbox" checked={restore} onChange={e => setRestore(e.target.checked)} />同时把草稿恢复为 v{r.version}（否则未发布的修改会保留）</label>
      {s.gray && <div style={{ marginTop: 14 }}><GrayStrategy value={strategy} onChange={setStrategy} version={s.gray.version} /></div>}
      <div style={{ marginTop: 14 }}><EmergencyFields gate={gate} value={ov} onChange={setOv} /></div>
    </Modal>
  )
}

// ---------- gray ----------
function GrayPanel({ s, base, canEdit, onChanged }: { s: State; base: string; canEdit: boolean; onChanged: () => void }) {
  const g = s.gray
  const [rules, setRules] = useState<GrayRules | null>(g ? { ...g.rules, ips: g.rules.ips || [], labels: g.rules.labels || [] } : null)
  const [confirm, setConfirm] = useState<'promote' | 'abort' | null>(null)
  const diff = useLoad(() => (g && s.head ? get<Change[]>(`${base}/diff?from=${s.head.id}&to=${g.releaseId}`) : Promise.resolve([])), [g?.releaseId])
  const [ov, setOv] = useState<Override>({})
  const [gate, setGate] = useState(s.gate)
  const { busy, run } = useAction()
  const onGate = (e: unknown) => { if (e instanceof ApiError && e.gate) setGate(e.gate) }
  if (!g || !rules) return <Empty icon="🌗" title="当前没有进行中的灰度">发布时勾选「灰度发布」，可以按比例、IP 网段或实例标签让一部分实例先拿到新配置。</Empty>
  return (
    <div style={{ padding: 20 }}>
      <div className="row" style={{ marginBottom: 16 }}>
        <div><div className="faint" style={{ fontSize: 13 }}>灰度版本</div><div style={{ fontSize: 22, fontWeight: 650 }} className="mono">v{g.version}</div></div>
        <div style={{ marginLeft: 28 }}><div className="faint" style={{ fontSize: 13 }}>已命中实例</div><div style={{ fontSize: 22, fontWeight: 650 }}>{g.instances}<span className="faint" style={{ fontSize: 14, fontWeight: 400 }}> / {s.instances}</span></div></div>
        <div style={{ marginLeft: 28 }}><div className="faint" style={{ fontSize: 13 }}>开始于</div><div>{g.createdBy} · {timeAgo(g.createdAt)}</div></div>
        {canEdit && <div className="row" style={{ marginLeft: 'auto', gap: 8 }}>
          <button className="btn danger" onClick={() => setConfirm('abort')}>撤销灰度</button>
          <button className="btn primary" onClick={() => setConfirm('promote')}><Icon name="rocket" />全量发布</button>
        </div>}
      </div>
      {s.instances > 0 && <div className="bar" style={{ marginBottom: 20 }}><i style={{ width: `${Math.min(100, (g.instances / s.instances) * 100)}%` }} /></div>}
      <h3 style={{ marginBottom: 10 }}>灰度规则</h3>
      <div className="faint" style={{ fontSize: 13, marginBottom: 12 }}>满足任意一条规则的实例拿到灰度配置。修改规则会立即推送，不需要重新发布。</div>
      <GrayRulesEditor rules={rules} onChange={canEdit ? setRules : () => {}} />
      {canEdit && gate && !gate.open && <div style={{ marginTop: 12 }}><EmergencyFields gate={gate} value={ov} onChange={setOv} /></div>}
      {canEdit && <div className="row" style={{ justifyContent: 'flex-end', marginTop: 12 }}><button className="btn" disabled={busy || gateBlocks(gate, ov)} onClick={() => run(() => put(base + '/gray', { ...rules, ...ov }), '灰度规则已更新').then(onChanged).catch(onGate)}>保存规则</button></div>}
      <h3 style={{ margin: '22px 0 10px' }}>灰度内容（相对线上版本）</h3>
      {diff.data && <DiffView changes={diff.data} />}
      {confirm === 'promote' && <Confirm title={`把 v${g.version} 全量发布？`} body={gate && !gate.open ? (gateBlocks(gate, ov) ? gateText(gate) + ' 请先在上方勾选紧急发布并填写原因。' : `紧急发布：${ov.emergencyReason}。所有实例都会拿到灰度版本的配置，灰度结束。`) : '所有实例都会拿到灰度版本的配置，灰度结束。'} okText="全量发布"
        onOk={() => { if (gateBlocks(gate, ov)) return; return run(() => post(base + '/gray/promote', ov), '已全量发布').then(onChanged).catch(onGate) }} onClose={() => setConfirm(null)} />}
      {confirm === 'abort' && <Confirm title="撤销这次灰度？" body="灰度实例会立刻回到线上版本，灰度版本保留在历史里。" danger okText="撤销灰度"
        onOk={() => run(() => post(base + '/gray/abort'), '灰度已撤销').then(onChanged)} onClose={() => setConfirm(null)} />}
    </div>
  )
}

// ---------- instances ----------
function Instances({ base }: { base: string }) {
  const q = useLoad(() => get<Instance[]>(base + '/instances'), [base])
  useEffect(() => { const t = setInterval(q.reload, 5000); return () => clearInterval(t) }, [base]) // eslint-disable-line
  if (!q.data) return <div style={{ minHeight: 200 }} />
  if (!q.data.length) return <Empty icon="🛰️" title="暂无在线实例">客户端拉取或订阅这个命名空间后会出现在这里（5 分钟内有活动即视为在线）。</Empty>
  return (
    <table className="tbl">
      <thead><tr><th>实例</th><th>IP</th><th>标签</th><th>当前版本</th><th>连接</th><th>最近活动</th></tr></thead>
      <tbody>{q.data.map(i => (
        <tr key={i.id + i.ip}>
          <td className="mono">{i.id || '—'}</td><td className="mono">{i.ip}</td>
          <td><div className="chips">{i.labels?.map(l => <span key={l} className="chip">{l}</span>)}</div></td>
          <td><span className="mono">v{i.version}</span> {i.gray && <span className="badge amber">灰度</span>}</td>
          <td>{i.watching ? <span className="badge green"><span className="dot" />实时推送</span> : <span className="badge">轮询</span>}</td>
          <td className="faint">{timeAgo(i.lastSeen)}</td>
        </tr>))}</tbody>
    </table>
  )
}

// ---------- settings ----------
function Settings({ s, onChanged }: { s: State; onChanged: () => void }) {
  const n = s.namespace
  const [f, setF] = useState({ description: n.description, schema: n.schema, requireApproval: n.requireApproval, public: !!n.public })
  const [deleting, setDeleting] = useState(false)
  const [err, setErr] = useState('')
  const { busy, run } = useAction()
  const isOwner = s.role === 'owner'
  const sample = n.format === 'properties'
    ? '{\n  "type": "object",\n  "required": ["server.port"],\n  "properties": {\n    "server.port": { "type": "integer", "minimum": 1, "maximum": 65535 },\n    "feature.enabled": { "type": "boolean" }\n  }\n}'
    : '{\n  "type": "object",\n  "required": ["timeoutMs"],\n  "properties": {\n    "timeoutMs": { "type": "integer", "minimum": 100 }\n  }\n}'
  return (
    <div style={{ padding: 20, maxWidth: 760 }}>
      <label className="field"><span>描述</span><input className="input" disabled={!isOwner} value={f.description} onChange={e => setF({ ...f, description: e.target.value })} /></label>
      <label className="field"><span>JSON Schema 校验</span>
        <textarea className="textarea" style={{ minHeight: 200 }} disabled={!isOwner || n.format === 'text'} value={f.schema} onChange={e => setF({ ...f, schema: e.target.value })} placeholder={n.format === 'text' ? 'text 格式不支持 Schema' : sample} spellCheck={false} />
        <span className="hint">{n.format === 'properties' ? 'properties 的值会先按数字、布尔值自动转换再校验。' : '发布前校验整篇文档。'}不满足 Schema 的配置无法发布。</span>
      </label>
      <label className="check" style={{ marginBottom: 18 }}><input type="checkbox" disabled={!isOwner} checked={f.requireApproval} onChange={e => setF({ ...f, requireApproval: e.target.checked })} />
        <span><b>发布需要审批</b> <span className="muted">· 发布前要由另一位负责人批准（四眼原则）</span></span></label>
      {!n.linkApp && n.name !== 'application' && <div className="field">
        <label className="check"><input type="checkbox" disabled={!isOwner} checked={f.public} onChange={e => setF({ ...f, public: e.target.checked })} /><span><b>公共命名空间</b> <span className="muted">· 其他应用可以关联它，并按应用覆盖部分配置</span></span></label>
        {n.public && <span className="hint">{s.consumers?.length ? `已被 ${s.consumers.join('、')} 关联，这些应用都取消关联后才能改回普通命名空间或删除。` : '还没有应用关联。'}</span>}
      </div>}
      {n.linkApp && <div className="banner indigo">这是关联自 <b>{n.linkApp}</b> 的公共命名空间。Schema 在公共命名空间和这里都会检查：先按这里的 Schema 检查覆盖部分，再按公共 Schema 检查合并后的结果。</div>}
      {err && <div className="banner red">{err}</div>}
      {isOwner ? (
        <div className="row">
          <button className="btn primary" disabled={busy} onClick={() => { setErr(''); run(() => put(`/api/apps/${enc(s.scope.app)}/namespaces/${enc(n.name)}`, f), '设置已保存').then(onChanged).catch(e => e instanceof ApiError && setErr(e.message)) }}>保存设置</button>
          {n.name !== 'application' && <button className="btn danger" style={{ marginLeft: 'auto' }} onClick={() => setDeleting(true)}><Icon name="trash" />{n.linkApp ? '取消关联' : '删除命名空间'}</button>}
        </div>
      ) : <div className="faint">只有应用负责人可以修改这些设置。</div>}
      {deleting && <Confirm title={n.linkApp ? `取消关联 ${n.name}？` : `删除命名空间 ${n.name}？`} danger okText={n.linkApp ? '取消关联' : '永久删除'}
        body={n.linkApp ? '本应用里写的覆盖配置和发布历史会被删除，客户端将再也拉不到这个命名空间。公共命名空间本身不受影响。此操作不能撤销。' : '所有环境里这个命名空间的草稿、发布历史和灰度都会被删除，客户端将再也拉不到它。此操作不能撤销。'}
        onOk={() => run(() => del(`/api/apps/${enc(s.scope.app)}/namespaces/${enc(n.name)}`), n.linkApp ? '已取消关联' : '命名空间已删除').then(onChanged)} onClose={() => setDeleting(false)} />}
    </div>
  )
}
