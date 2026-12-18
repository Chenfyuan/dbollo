import { Fragment, useEffect, useState } from 'react'
import { DeliveryStatus, enc, get, post, Webhook, WebhookDelivery } from '../api'
import { Confirm, Empty, fmtTime, Icon, timeAgo, useAction } from '../ui'

export const PAGE = 50

export const deliveryStatusName: Record<DeliveryStatus, [string, string]> = {
  pending: ['待投递', 'blue'],
  sent: ['成功', 'green'],
  failed: ['失败', 'red'],
  cancelled: ['已取消', ''],
}

export const eventName: Record<string, string> = {
  'release.publish': '发布', 'release.gray': '灰度发布', 'release.promote': '灰度全量', 'release.rollback': '回滚',
  'release.abort': '撤销灰度', 'release.schedule-failed': '定时发布失败', 'release.schedule-stale': '定时发布失效',
  'release.schedule-cancelled': '定时发布取消',
}
export const eventText = (e: string) => eventName[e] || e

export interface DeliveryFilter { status: '' | DeliveryStatus; hook: number; event: string }

/** Query string for GET /api/apps/{app}/webhook-deliveries. */
export function deliveryQuery(f: DeliveryFilter, before?: number) {
  const q = new URLSearchParams({ limit: String(PAGE) })
  if (f.status) q.set('status', f.status)
  if (f.hook) q.set('hook', String(f.hook))
  if (f.event) q.set('event', f.event)
  if (before) q.set('before', String(before))
  return '?' + q.toString()
}

/** Short label for a webhook's "last delivery" column: "204 @ ts | body" → 204. */
export function lastStatusBadge(last: string): { text: string; tone: string } | null {
  if (!last) return null
  if (last === 'hook disabled') return { text: '已停用', tone: '' }
  if (last.startsWith('error: ')) return { text: '请求失败', tone: 'red' }
  const code = parseInt(last, 10)
  if (!code) return { text: last.slice(0, 24), tone: 'red' }
  return { text: 'HTTP ' + code, tone: code < 300 ? 'green' : 'red' }
}

/** Where the delivery stands, in a few words for the 次数 column's tooltip and the detail row. */
export function attemptsText(d: Pick<WebhookDelivery, 'status' | 'attempts' | 'maxAttempts' | 'nextAt'>) {
  if (d.status === 'pending') return d.attempts ? `已试 ${d.attempts} 次，还会自动重试` : '排队中，马上投递'
  if (d.status === 'sent') return d.attempts > 1 ? `第 ${d.attempts} 次成功` : '一次成功'
  if (d.status === 'cancelled') return 'Webhook 已停用，这条没有发出'
  return d.attempts >= d.maxAttempts ? `${d.attempts} 次都失败了，不再自动重试` : `试了 ${d.attempts} 次后失败`
}

const canRetry = (d: WebhookDelivery) => d.status === 'failed' || d.status === 'cancelled'

export function WebhookDeliveries({ app, hooks, isOwner }: { app: string; hooks: Webhook[]; isOwner: boolean }) {
  const [f, setF] = useState<DeliveryFilter>({ status: '', hook: 0, event: '' })
  const [rows, setRows] = useState<WebhookDelivery[] | null>(null)
  const [more, setMore] = useState(false)
  const [err, setErr] = useState('')
  const [open, setOpen] = useState<number | null>(null)
  const [retrying, setRetrying] = useState<WebhookDelivery | null>(null)
  const [tick, setTick] = useState(0)
  const { run } = useAction()

  useEffect(() => {
    if (!isOwner) return
    let live = true
    get<WebhookDelivery[]>(`/api/apps/${enc(app)}/webhook-deliveries` + deliveryQuery(f))
      .then(r => { if (live) { setRows(r); setMore(r.length === PAGE); setErr('') } })
      .catch(e => live && setErr(e.message))
    return () => { live = false }
  }, [app, f, tick, isOwner])

  const loadMore = async () => {
    const last = rows?.[rows.length - 1]
    if (!last) return
    const next = await get<WebhookDelivery[]>(`/api/apps/${enc(app)}/webhook-deliveries` + deliveryQuery(f, last.id))
    setRows(r => [...(r || []), ...next])
    setMore(next.length === PAGE)
  }

  const head = (
    <div className="card-h" style={{ borderTop: '1px solid var(--border)', flexWrap: 'wrap' }}>
      <Icon name="history" /><h3>投递记录</h3><span className="faint" style={{ fontSize: 12.5 }}>保留最近 7 天，点一行看发出的内容</span>
      {isOwner && <div className="actions" style={{ flexWrap: 'wrap' }}>
        <div className="seg">
          {([['', '全部'], ['pending', '待投递'], ['sent', '成功'], ['failed', '失败'], ['cancelled', '已取消']] as const).map(([k, l]) =>
            <button key={k} className={f.status === k ? 'on' : ''} onClick={() => setF({ ...f, status: k })}>{l}</button>)}
        </div>
        <select className="select" style={{ width: 200 }} value={f.hook} onChange={e => setF({ ...f, hook: Number(e.target.value) })}>
          <option value={0}>全部地址</option>{hooks.map(h => <option key={h.id} value={h.id}>{h.url}</option>)}
        </select>
        <select className="select" style={{ width: 130 }} value={f.event} onChange={e => setF({ ...f, event: e.target.value })}>
          <option value="">全部事件</option>{Object.entries(eventName).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
        </select>
        <button className="btn sm" onClick={() => setTick(t => t + 1)}>刷新</button>
      </div>}
    </div>
  )

  if (!isOwner) return <div>{head}<div className="card-b faint" style={{ fontSize: 13 }}>投递记录里有发出去的完整内容，只有应用负责人能查看和重试。</div></div>
  return (
    <div>
      {head}
      {err && <div className="card-b"><div className="banner red" style={{ marginBottom: 0 }}>{err}</div></div>}
      {rows && !rows.length ? <Empty icon="📭" title={f.status || f.hook || f.event ? '没有符合条件的投递' : '还没有投递记录'}>发布、灰度、回滚之后会出现在这里。</Empty> : (
        <table className="tbl">
          <thead><tr><th style={{ width: 140 }}>时间</th><th>事件</th><th>地址</th><th style={{ width: 80 }}>状态</th><th style={{ width: 70 }}>次数</th><th>失败原因</th><th /></tr></thead>
          <tbody>{rows?.map(d => {
            const [label, tone] = deliveryStatusName[d.status] || [d.status, '']
            const p = d.payload || {}
            return (
              <Fragment key={d.id}>
                <tr className="clickable" onClick={() => setOpen(open === d.id ? null : d.id)}>
                  <td className="faint" style={{ fontSize: 13 }} title={fmtTime(d.createdAt)}>{timeAgo(d.createdAt)}</td>
                  <td>{eventText(d.event)}{p.env && <div className="faint mono" style={{ fontSize: 12 }}>{[p.env, p.cluster, p.namespace].filter(Boolean).join(' / ')}</div>}</td>
                  <td className="mono" style={{ fontSize: 12.5, wordBreak: 'break-all', maxWidth: 260 }}>{d.hookUrl || <span className="faint">已删除</span>}</td>
                  <td><span className={'badge ' + tone}>{label}</span></td>
                  <td className="mono" style={{ fontSize: 13 }} title={attemptsText(d)}>{d.attempts}/{d.maxAttempts}</td>
                  <td style={{ fontSize: 13, wordBreak: 'break-all', maxWidth: 320 }}>
                    {d.error ? <span style={{ color: 'var(--red)' }}>{d.error}</span> : d.responseCode ? <span className="faint">HTTP {d.responseCode}</span> : <span className="faint">—</span>}
                    {d.status === 'pending' && d.nextAt && <div className="faint" style={{ fontSize: 12 }}>下次重试 {fmtTime(d.nextAt)}</div>}
                  </td>
                  <td className="acts" onClick={e => e.stopPropagation()}>
                    {canRetry(d) && <button className="btn sm" onClick={() => setRetrying(d)}><Icon name="undo" size={13} />重试</button>}
                  </td>
                </tr>
                {open === d.id && <tr><td colSpan={7} style={{ background: 'var(--panel-2)' }}>
                  <dl className="kv" style={{ marginBottom: 12 }}>
                    <dt>投递 ID</dt><dd className="mono">{d.id}<span className="faint">（请求头 X-Dbollo-Delivery，重试时不变，可用来去重）</span></dd>
                    <dt>进度</dt><dd>{attemptsText(d)}</dd>
                    <dt>最近一次</dt><dd className="mono" style={{ fontSize: 12.5, wordBreak: 'break-all' }}>{d.lastStatus || '还没有发出'}</dd>
                    <dt>更新于</dt><dd>{fmtTime(d.updatedAt)}</dd>
                  </dl>
                  {d.payload && <pre className="code-block">{JSON.stringify(d.payload, null, 2)}</pre>}
                </td></tr>}
              </Fragment>
            )
          })}</tbody>
        </table>
      )}
      {more && <div style={{ padding: 14, textAlign: 'center' }}><button className="btn" onClick={() => loadMore().catch(e => setErr(e.message))}>加载更多</button></div>}
      {retrying && <Confirm title="重新投递这条 Webhook？" okText="重新投递"
        body={<>会用原来的内容和同一个投递 ID 再发一次到 <code className="mono">{retrying.hookUrl}</code>。{retrying.attempts >= retrying.maxAttempts ? '这次只试一次，失败了不会再自动重试。' : '没成功的话会接着按原来的间隔自动重试。'}</>}
        onOk={() => run(() => post(`/api/apps/${enc(app)}/webhook-deliveries/${retrying.id}/retry`), '已重新排队，几秒内会投递').then(() => setTimeout(() => setTick(t => t + 1), 1500))}
        onClose={() => setRetrying(null)} />}
    </div>
  )
}
