import { useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { ApiError, ChangeRequest, Gate, get, nsPath, Override, post, State } from '../api'
import { Topbar, useSession } from '../App'
import { DiffView, Empty, fmtTime, Icon, Modal, statusName, timeAgo, useAction, useLoad } from '../ui'
import { EmergencyFields, GrayStrategy, grayText } from './NamespacePanel'

export default function Requests() {
  const [sp, setSp] = useSearchParams()
  const status = sp.get('status') ?? 'open'
  const list = useLoad(() => get<ChangeRequest[]>('/api/requests' + (status ? '?status=' + status : '')), [status])
  const openId = Number(sp.get('id') || 0)
  const setQ = (k: string, v: string) => { const n = new URLSearchParams(sp); if (v) n.set(k, v); else n.delete(k); setSp(n) }
  return (
    <>
      <Topbar><b>发布审批</b></Topbar>
      <div className="content">
        <div className="page-head"><div><h1>发布审批</h1><p>开启「发布需要审批」的命名空间，改动要由另一位负责人批准后才会生效。</p></div></div>
        <div className="seg" style={{ marginBottom: 14 }}>
          {[['open', '待审批'], ['approved', '已通过'], ['rejected', '已驳回'], ['', '全部']].map(([k, l]) => <button key={k} className={status === k ? 'on' : ''} onClick={() => setQ('status', k || '')}>{l}</button>)}
        </div>
        <div className="card">
          {list.data && !list.data.length ? <Empty icon="✅" title={status === 'open' ? '没有待审批的发布' : '没有记录'} /> : (
            <table className="tbl">
              <thead><tr><th>申请</th><th>位置</th><th>提交人</th><th>状态</th><th>时间</th></tr></thead>
              <tbody>{list.data?.map(r => (
                <tr key={r.id} className="clickable" onClick={() => setQ('id', String(r.id))}>
                  <td><div style={{ fontWeight: 500 }}>#{r.id} {r.title || '未命名发布'}</div>{r.gray && <span className="badge amber" style={{ marginTop: 4 }}>灰度：{grayText(r.gray)}</span>}{r.scheduledAt && <span className="badge blue" style={{ marginTop: 4 }}>定时 {fmtTime(r.scheduledAt)}</span>}</td>
                  <td className="mono" style={{ fontSize: 12.5 }}>{r.scope.app}<br /><span className="faint">{r.scope.env} / {r.scope.cluster} / {r.scope.namespace}</span></td>
                  <td>{r.author}</td>
                  <td><span className={'badge ' + statusName[r.status][1]}>{statusName[r.status][0]}</span>{r.canReview && r.status === 'open' && <div style={{ fontSize: 12, color: 'var(--accent)', marginTop: 4 }}>等你审批</div>}</td>
                  <td className="faint">{timeAgo(r.createdAt)}</td>
                </tr>))}</tbody>
            </table>
          )}
        </div>
      </div>
      {openId > 0 && <RequestModal id={openId} onClose={() => setQ('id', '')} onDone={list.reload} />}
    </>
  )
}

function RequestModal({ id, onClose, onDone }: { id: number; onClose: () => void; onDone: () => void }) {
  const r = useLoad(() => get<ChangeRequest>('/api/requests/' + id), [id])
  const [comment, setComment] = useState('')
  const [err, setErr] = useState('')
  const [strategy, setStrategy] = useState('')
  const [ov, setOv] = useState<Override>({})
  const [gate, setGate] = useState<Gate | null>(null)
  const { busy, run } = useAction()
  const { me, refreshCounts } = useSession()
  const x = r.data
  const reviewing = !!x && x.status === 'open' && x.canReview
  // the namespace's live state tells the reviewer about an active gray release
  // and whether the release window or a freeze would block publishing now
  const st = useLoad(() => (x && reviewing ? get<State>(nsPath(x.scope)) : Promise.resolve(null)), [x?.id, reviewing])
  const now = !x?.scheduledAt || new Date(x.scheduledAt).getTime() <= Date.now()
  const g = gate || (now ? st.data?.gate : null)
  const needStrategy = now && !!st.data?.gray && !x?.gray
  const blocked = (needStrategy && !strategy) || (!!g && !g.open && !(ov.emergency && ov.emergencyReason?.trim()))
  const act = (a: 'approve' | 'reject', ok: string) => {
    setErr('')
    const body = a === 'approve' ? { comment, grayStrategy: needStrategy ? strategy : undefined, ...ov } : { comment }
    run(() => post(`/api/requests/${id}/${a}`, body), ok).then(() => { onDone(); refreshCounts(); r.reload() })
      .catch(e => { if (e instanceof ApiError) { if (e.gate) setGate(e.gate); else setErr(e.message) } })
  }
  return (
    <Modal wide title={x ? `#${x.id} ${x.title || '未命名发布'}` : '发布申请'} onClose={onClose} footer={x?.status === 'open' ? <>
      {x.author === me.user && <button className="btn" style={{ marginRight: 'auto' }} disabled={busy} onClick={() => act('reject', '申请已撤回')}>撤回申请</button>}
      {x.canReview && <>
        <button className="btn danger" disabled={busy} onClick={() => act('reject', '已驳回')}>驳回</button>
        <button className="btn primary" disabled={busy || (blocked && now)} onClick={() => act('approve', now ? '已批准并发布' : '已批准，会按时发布')}><Icon name="check" />{now ? '批准并发布' : '批准并定时发布'}</button>
      </>}
    </> : undefined}>
      {x && <>
        <dl className="kv" style={{ marginBottom: 16 }}>
          <dt>状态</dt><dd><span className={'badge ' + statusName[x.status][1]}>{statusName[x.status][0]}</span></dd>
          <dt>位置</dt><dd><Link to={`/apps/${x.scope.app}?env=${x.scope.env}&cluster=${x.scope.cluster}&ns=${x.scope.namespace}`} className="mono">{x.scope.app} / {x.scope.env} / {x.scope.cluster} / {x.scope.namespace}</Link></dd>
          <dt>提交人</dt><dd>{x.author} · {fmtTime(x.createdAt)}</dd>
          {x.description && <><dt>说明</dt><dd>{x.description}</dd></>}
          {x.gray && <><dt>发布方式</dt><dd>灰度：{grayText(x.gray)}</dd></>}
          {x.scheduledAt && <><dt>发布时间</dt><dd>定时 {fmtTime(x.scheduledAt)}{x.status === 'approved' && x.scheduleId && !x.releaseId ? '（已排期）' : ''}</dd></>}
          {x.reviewer && <><dt>审批人</dt><dd>{x.reviewer}{x.reviewComment && ` · “${x.reviewComment}”`}</dd></>}
        </dl>
        {x.status === 'stale' && <div className="banner amber">提交后草稿又被修改过，这个申请已失效，需要重新提交。</div>}
        <h3 style={{ marginBottom: 8 }}>改动内容</h3>
        <DiffView changes={x.changes || []} />
        {reviewing && <label className="field" style={{ marginTop: 16 }}><span>审批意见</span><input className="input" value={comment} onChange={e => setComment(e.target.value)} placeholder="可选" /></label>}
        {reviewing && needStrategy && st.data?.gray && <GrayStrategy value={strategy} onChange={setStrategy} version={st.data.gray.version} />}
        {reviewing && now && <EmergencyFields gate={g} value={ov} onChange={setOv} />}
        {reviewing && !now && <div className="faint" style={{ fontSize: 13 }}>批准后会在 {fmtTime(x.scheduledAt)} 发布。到点时会检查发布窗口和变更冻结，不满足就不发布并记录原因。</div>}
        {x.status === 'open' && !x.canReview && x.author === me.user && <div className="faint" style={{ marginTop: 14, fontSize: 13 }}>需要另一位应用负责人审批，你自己不能批准自己的申请。</div>}
        {err && <div className="banner red" style={{ marginTop: 12 }}>{err}</div>}
      </>}
    </Modal>
  )
}
