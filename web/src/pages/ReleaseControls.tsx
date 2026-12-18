import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { ApiError, del, enc, Env, Freeze, get, post, put, ReleasePolicy, Schedule, ScheduleStatus, Window } from '../api'
import { Topbar, useSession } from '../App'
import { Confirm, DiffView, Empty, fmtTime, Icon, Modal, useAction, useLoad } from '../ui'

const dayNames = ['一', '二', '三', '四', '五', '六', '日']
export const scheduleStatus: Record<ScheduleStatus, [string, string]> = {
  pending: ['等待执行', 'blue'], running: ['执行中', 'blue'], done: ['已发布', 'green'], failed: ['未发布', 'red'], stale: ['已作废', ''], cancelled: ['已取消', ''],
}

export function windowText(w: Window) {
  const days = w.days.length === 7 ? '每天' : w.days.length === 5 && w.days.every((d, i) => d === i + 1) ? '工作日' : '周' + w.days.map(d => dayNames[d - 1]).join('、')
  return `${days} ${w.start}–${w.end <= w.start ? '次日 ' : ''}${w.end}`
}

function toInput(iso?: string) {
  const d = iso ? new Date(iso) : new Date()
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`
}

// ---------- per-app: release windows + app freezes (in 应用设置) ----------
export function AppControls({ app, isOwner }: { app: string; isOwner: boolean }) {
  const envs = useLoad(() => get<Env[]>('/api/envs'), [])
  const freezes = useLoad(() => get<Freeze[]>(`/api/freezes?app=${enc(app)}`), [app])
  const [adding, setAdding] = useState(false)
  return (
    <div className="card-b">
      <h3 style={{ marginBottom: 4 }}>发布窗口</h3>
      <p className="faint" style={{ fontSize: 13, marginTop: 0 }}>设置后，这个环境只能在窗口内发布、回滚和灰度转全量；窗口外负责人可以填写原因紧急发布。没有设置窗口的环境随时可以发布。</p>
      {envs.data?.map(e => <EnvPolicy key={e.name} app={app} env={e.name} isOwner={isOwner} />)}
      <div className="row" style={{ marginTop: 28, marginBottom: 4 }}>
        <h3>变更冻结</h3>
        {isOwner && <button className="btn sm" style={{ marginLeft: 'auto' }} onClick={() => setAdding(true)}><Icon name="plus" size={13} />新建冻结</button>}
      </div>
      <p className="faint" style={{ fontSize: 13, marginTop: 0 }}>冻结期间不能发布（包括定时发布），适合大促、节假日封版。全局冻结由管理员在「发布管控」页设置。</p>
      <FreezeTable list={freezes.data} canCancel={isOwner} onChanged={freezes.reload} />
      {adding && <FreezeModal app={app} envs={envs.data || []} onClose={() => setAdding(false)} onDone={freezes.reload} />}
    </div>
  )
}

function EnvPolicy({ app, env, isOwner }: { app: string; env: string; isOwner: boolean }) {
  const pol = useLoad(() => get<ReleasePolicy>(`/api/apps/${enc(app)}/envs/${enc(env)}/release-policy`), [app, env])
  const [edit, setEdit] = useState(false)
  const p = pol.data
  return (
    <div className="win-row">
      <b className="mono" style={{ width: 70 }}>{env}</b>
      <span className="grow">{!p ? '' : p.windows.length ? <>{p.windows.map(windowText).join('；')} <span className="faint">（{p.tz}）</span></> : <span className="faint">不限制</span>}</span>
      {isOwner && <button className="btn ghost sm" onClick={() => setEdit(true)}><Icon name="edit" size={13} />设置</button>}
      {edit && p && <PolicyModal app={app} env={env} p={p} onClose={() => setEdit(false)} onDone={pol.reload} />}
    </div>
  )
}

function PolicyModal({ app, env, p, onClose, onDone }: { app: string; env: string; p: ReleasePolicy; onClose: () => void; onDone: () => void }) {
  const [tz, setTz] = useState(p.tz)
  const [wins, setWins] = useState<Window[]>(p.windows.length ? p.windows : [])
  const [err, setErr] = useState('')
  const { busy, run } = useAction()
  const upd = (i: number, w: Partial<Window>) => setWins(wins.map((x, j) => (j === i ? { ...x, ...w } : x)))
  const save = () => { setErr(''); run(() => put(`/api/apps/${enc(app)}/envs/${enc(env)}/release-policy`, { tz, windows: wins }), '发布窗口已保存').then(() => { onDone(); onClose() }).catch(e => e instanceof ApiError && setErr(e.message)) }
  return (
    <Modal wide title={`${env} 的发布窗口`} onClose={onClose} footer={<><button className="btn" onClick={onClose}>取消</button><button className="btn primary" disabled={busy} onClick={save}>保存</button></>}>
      <label className="field"><span>时区</span><input className="input mono" style={{ maxWidth: 260 }} value={tz} onChange={e => setTz(e.target.value.trim())} placeholder="Asia/Shanghai" /></label>
      {wins.length === 0 && <div className="faint" style={{ marginBottom: 10 }}>没有窗口：这个环境随时可以发布。</div>}
      {wins.map((w, i) => (
        <div key={i} className="win-row">
          <div className="days">{dayNames.map((n, d) => <button key={d} type="button" className={w.days.includes(d + 1) ? 'on' : ''} onClick={() => upd(i, { days: w.days.includes(d + 1) ? w.days.filter(x => x !== d + 1) : [...w.days, d + 1].sort() })}>{n}</button>)}</div>
          <input type="time" className="input" style={{ width: 120 }} value={w.start} onChange={e => upd(i, { start: e.target.value })} />
          <span>到</span>
          <input className="input mono" style={{ width: 90 }} value={w.end} onChange={e => upd(i, { end: e.target.value })} placeholder="18:00" />
          {w.end && w.end <= w.start && <span className="badge">跨天</span>}
          <button className="btn ghost icon" title="删除" onClick={() => setWins(wins.filter((_, j) => j !== i))}><Icon name="trash" size={14} /></button>
        </div>
      ))}
      <button className="btn sm" style={{ marginTop: 10 }} onClick={() => setWins([...wins, { days: [1, 2, 3, 4, 5], start: '10:00', end: '18:00' }])}><Icon name="plus" size={13} />添加窗口</button>
      <p className="faint" style={{ fontSize: 12.5 }}>结束时间早于开始时间表示跨天，例如周五 22:00 到 02:00 包含周六凌晨。结束时间可以写 24:00。</p>
      {err && <div className="banner red">{err}</div>}
    </Modal>
  )
}

function FreezeTable({ list, canCancel, onChanged, showApp }: { list: Freeze[] | null; canCancel: boolean | ((f: Freeze) => boolean); onChanged: () => void; showApp?: boolean }) {
  const [cancel, setCancel] = useState<Freeze | null>(null)
  const { run } = useAction()
  if (!list) return null
  if (!list.length) return <Empty icon="🧊" title="没有冻结" />
  const can = (f: Freeze) => (typeof canCancel === 'function' ? canCancel(f) : canCancel)
  const now = Date.now()
  return (
    <>
      <table className="tbl">
        <thead><tr>{showApp && <th>范围</th>}<th>环境</th><th>时间</th><th>原因</th><th>状态</th><th /></tr></thead>
        <tbody>{list.map(f => {
          const over = new Date(f.endAt).getTime() <= now
          return (
            <tr key={f.id}>
              {showApp && <td>{f.app ? <Link to={`/apps/${f.app}/settings`} className="mono">{f.app}</Link> : <span className="badge red">全局</span>}</td>}
              <td className="mono">{f.env || '全部'}</td>
              <td style={{ fontSize: 13 }}>{fmtTime(f.startAt)} → {fmtTime(f.endAt)}</td>
              <td>{f.reason}<div className="faint" style={{ fontSize: 12 }}>{f.createdBy}</div></td>
              <td>{f.cancelledBy ? <span className="badge">已取消</span> : f.active ? <span className="badge red">冻结中</span> : over ? <span className="badge">已结束</span> : <span className="badge amber">未开始</span>}</td>
              <td className="acts">{can(f) && !f.cancelledBy && !over && <button className="btn ghost sm" onClick={() => setCancel(f)}>取消</button>}</td>
            </tr>
          )
        })}</tbody>
      </table>
      {cancel && <Confirm title="取消这个冻结？" body={`「${cancel.reason}」取消后马上可以发布。`} okText="取消冻结" danger onOk={() => run(() => del(`/api/freezes/${cancel.id}`), '冻结已取消').then(onChanged)} onClose={() => setCancel(null)} />}
    </>
  )
}

function FreezeModal({ app, envs, onClose, onDone }: { app: string; envs: Env[]; onClose: () => void; onDone: () => void }) {
  const [env, setEnv] = useState('')
  const [start, setStart] = useState(toInput())
  const [end, setEnd] = useState(toInput(new Date(Date.now() + 2 * 86400e3).toISOString()))
  const [reason, setReason] = useState('')
  const [err, setErr] = useState('')
  const { busy, run } = useAction()
  const save = () => {
    setErr('')
    run(() => post('/api/freezes', { app, env, startAt: new Date(start).toISOString(), endAt: new Date(end).toISOString(), reason }), '冻结已创建')
      .then(() => { onDone(); onClose() }).catch(e => e instanceof ApiError && setErr(e.message))
  }
  return (
    <Modal title={app ? '新建变更冻结' : '新建全局冻结'} onClose={onClose} footer={<><button className="btn" onClick={onClose}>取消</button><button className="btn primary" disabled={busy || !reason.trim()} onClick={save}>创建</button></>}>
      {!app && <div className="banner red">全局冻结对所有应用生效，期间只有管理员可以紧急发布。</div>}
      <label className="field"><span>环境</span><select className="select" value={env} onChange={e => setEnv(e.target.value)}><option value="">全部环境</option>{envs.map(e => <option key={e.name} value={e.name}>{e.name}</option>)}</select></label>
      <div className="row" style={{ gap: 12 }}>
        <label className="field grow"><span>开始</span><input type="datetime-local" className="input" value={start} onChange={e => setStart(e.target.value)} /></label>
        <label className="field grow"><span>结束</span><input type="datetime-local" className="input" value={end} onChange={e => setEnd(e.target.value)} /></label>
      </div>
      <label className="field"><span>原因</span><input className="input" value={reason} onChange={e => setReason(e.target.value)} placeholder="例如：双十二大促封版" /></label>
      {err && <div className="banner red">{err}</div>}
    </Modal>
  )
}

// ---------- global page: 发布管控 ----------
export default function ReleaseControls() {
  const { me } = useSession()
  const envs = useLoad(() => get<Env[]>('/api/envs'), [])
  const freezes = useLoad(() => get<Freeze[]>('/api/freezes'), [])
  const [status, setStatus] = useState<string>('pending')
  const schedules = useLoad(() => get<Schedule[]>('/api/schedules' + (status ? '?status=' + status : '')), [status])
  const [adding, setAdding] = useState(false)
  const [open, setOpen] = useState<number | null>(null)
  useEffect(() => { document.title = '发布管控 · Dbollo' }, [])
  return (
    <>
      <Topbar><b>发布管控</b></Topbar>
      <div className="content">
        <div className="page-head"><div><h1>发布管控</h1><p>定时发布、变更冻结一览。发布窗口在各应用的「应用设置 → 发布管控」里按环境设置。</p></div></div>
        <div className="card" style={{ marginBottom: 18 }}>
          <div className="card-h"><h2>变更冻结</h2>{me.admin && <button className="btn sm" style={{ marginLeft: 'auto' }} onClick={() => setAdding(true)}><Icon name="plus" size={13} />新建全局冻结</button>}</div>
          <FreezeTable list={freezes.data} showApp canCancel={f => (f.app ? false : me.admin)} onChanged={freezes.reload} />
        </div>
        <div className="card">
          <div className="card-h"><h2>定时发布</h2>
            <div className="seg" style={{ marginLeft: 'auto' }}>
              {[['pending', '等待执行'], ['done', '已发布'], ['failed', '未发布'], ['', '全部']].map(([k, l]) => <button key={k} className={status === k ? 'on' : ''} onClick={() => setStatus(k)}>{l}</button>)}
            </div>
          </div>
          {schedules.data && !schedules.data.length ? <Empty icon="⏰" title="没有定时发布" /> : (
            <table className="tbl">
              <thead><tr><th>发布</th><th>位置</th><th>执行时间</th><th>状态</th></tr></thead>
              <tbody>{schedules.data?.map(x => (
                <tr key={x.id} className="clickable" onClick={() => setOpen(x.id)}>
                  <td><div style={{ fontWeight: 500 }}>{x.title || '未命名发布'}</div><div className="faint" style={{ fontSize: 12 }}>{x.createdBy}{x.requestId ? ` · 来自审批 #${x.requestId}` : ''}</div></td>
                  <td className="mono" style={{ fontSize: 12.5 }}>{x.scope.app}<br /><span className="faint">{x.scope.env} / {x.scope.cluster} / {x.scope.namespace}</span></td>
                  <td>{fmtTime(x.runAt)}</td>
                  <td><span className={'badge ' + scheduleStatus[x.status][1]}>{scheduleStatus[x.status][0]}</span>{x.message && <div className="faint" style={{ fontSize: 12, marginTop: 3, maxWidth: 260 }}>{x.message}</div>}</td>
                </tr>))}</tbody>
            </table>
          )}
        </div>
      </div>
      {adding && <FreezeModal app="" envs={envs.data || []} onClose={() => setAdding(false)} onDone={freezes.reload} />}
      {open && <ScheduleModal id={open} onClose={() => setOpen(null)} onDone={schedules.reload} />}
    </>
  )
}

function ScheduleModal({ id, onClose, onDone }: { id: number; onClose: () => void; onDone: () => void }) {
  const q = useLoad(() => get<Schedule>('/api/schedules/' + id), [id])
  const { busy, run } = useAction()
  const x = q.data
  return (
    <Modal wide title={x ? x.title || '定时发布' : '定时发布'} onClose={onClose} footer={x?.canCancel ? <>
      <button className="btn danger" disabled={busy} onClick={() => run(() => post(`/api/schedules/${id}/cancel`), '定时发布已取消').then(() => { onDone(); q.reload() })}>取消定时发布</button></> : undefined}>
      {x && <>
        <dl className="kv" style={{ marginBottom: 16 }}>
          <dt>状态</dt><dd><span className={'badge ' + scheduleStatus[x.status][1]}>{scheduleStatus[x.status][0]}</span>{x.message && <span className="faint"> · {x.message}</span>}</dd>
          <dt>位置</dt><dd><Link className="mono" to={`/apps/${x.scope.app}?env=${x.scope.env}&cluster=${x.scope.cluster}&ns=${x.scope.namespace}`}>{x.scope.app} / {x.scope.env} / {x.scope.cluster} / {x.scope.namespace}</Link></dd>
          <dt>执行时间</dt><dd>{fmtTime(x.runAt)}</dd>
          <dt>创建人</dt><dd>{x.createdBy} · {fmtTime(x.createdAt)}</dd>
          {x.comment && <><dt>说明</dt><dd>{x.comment}</dd></>}
          {x.grayStrategy && <><dt>灰度处理</dt><dd>{x.grayStrategy === 'end' ? '结束灰度' : '保留灰度'}</dd></>}
        </dl>
        <h3 style={{ marginBottom: 8 }}>要发布的改动</h3>
        <DiffView changes={x.changes || []} />
      </>}
    </Modal>
  )
}
