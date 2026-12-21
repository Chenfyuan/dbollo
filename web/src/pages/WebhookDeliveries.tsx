import { Fragment, useEffect, useState } from 'react'
import { DeliveryStatus, enc, get, post, Webhook, WebhookDelivery } from '../api'
import { ChevronRight, RefreshCw } from 'lucide-react'
import { Banner, CodeBlock, Confirm, Empty, fmtTime, Icon, KV, Segmented, Tag, timeAgo, useAction } from '../ui'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { NativeSelect } from '@/components/ui/native-select'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'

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
    <div className="flex flex-wrap items-center gap-3 border-b px-5 py-3.5">
      <Icon name="history" className="text-muted-foreground" />
      <div className="min-w-0">
        <h3 className="font-semibold">投递记录</h3>
        <div className="text-xs text-muted-foreground">保留最近 7 天，点一行看发出的内容</div>
      </div>
      {isOwner && <div className="ml-auto flex flex-wrap items-center gap-2">
        <Segmented<DeliveryFilter['status']> size="sm" value={f.status} onChange={k => setF({ ...f, status: k })}
          options={[['', '全部'], ['pending', '待投递'], ['sent', '成功'], ['failed', '失败'], ['cancelled', '已取消']]} />
        <NativeSelect wrapperClassName="w-[200px]" className="h-8 text-xs" value={f.hook} onChange={e => setF({ ...f, hook: Number(e.target.value) })}>
          <option value={0}>全部地址</option>{hooks.map(h => <option key={h.id} value={h.id}>{h.url}</option>)}
        </NativeSelect>
        <NativeSelect wrapperClassName="w-[130px]" className="h-8 text-xs" value={f.event} onChange={e => setF({ ...f, event: e.target.value })}>
          <option value="">全部事件</option>{Object.entries(eventName).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
        </NativeSelect>
        <Button variant="outline" size="sm" onClick={() => setTick(t => t + 1)}><RefreshCw />刷新</Button>
      </div>}
    </div>
  )

  if (!isOwner) return <Card>{head}<div className="p-5 text-sm text-muted-foreground">投递记录里有发出去的完整内容，只有应用负责人能查看和重试。</div></Card>
  return (
    <Card className="overflow-hidden">
      {head}
      {err && <div className="px-5 pt-5"><Banner tone="red" className="mb-0">{err}</Banner></div>}
      {rows && !rows.length ? <Empty icon="inbox" title={f.status || f.hook || f.event ? '没有符合条件的投递' : '还没有投递记录'}>发布、灰度、回滚之后会出现在这里。</Empty> : (
        <Table>
          <TableHeader><TableRow className="hover:bg-transparent">
            <TableHead className="w-[140px]">时间</TableHead><TableHead>事件</TableHead><TableHead>地址</TableHead>
            <TableHead className="w-20">状态</TableHead><TableHead className="w-[70px]">次数</TableHead><TableHead>失败原因</TableHead><TableHead className="w-px" />
          </TableRow></TableHeader>
          <TableBody>{rows?.map(d => {
            const [label, tone] = deliveryStatusName[d.status] || [d.status, '']
            const p = d.payload || {}
            const isOpen = open === d.id
            return (
              <Fragment key={d.id}>
                <TableRow className={cn('cursor-pointer', isOpen && 'border-b-0 bg-muted/40')} onClick={() => setOpen(isOpen ? null : d.id)}>
                  <TableCell className="whitespace-nowrap text-[13px] text-muted-foreground" title={fmtTime(d.createdAt)}>
                    <span className="inline-flex items-center gap-1.5"><ChevronRight className={cn('size-3.5 shrink-0 transition-transform', isOpen && 'rotate-90')} />{timeAgo(d.createdAt)}</span>
                  </TableCell>
                  <TableCell>
                    <div className="font-medium">{eventText(d.event)}</div>
                    {p.env && <div className="mt-0.5 font-mono text-xs text-muted-foreground">{[p.env, p.cluster, p.namespace].filter(Boolean).join(' / ')}</div>}
                  </TableCell>
                  <TableCell className="max-w-[260px] break-all font-mono text-[12.5px]">{d.hookUrl || <span className="text-muted-foreground">已删除</span>}</TableCell>
                  <TableCell><Tag tone={tone}>{label}</Tag></TableCell>
                  <TableCell className="font-mono text-[13px] tabular-nums" title={attemptsText(d)}>{d.attempts}/{d.maxAttempts}</TableCell>
                  <TableCell className="max-w-[320px] break-all text-[13px]">
                    {d.error ? <span className="text-red-600 dark:text-red-400">{d.error}</span> : d.responseCode ? <span className="text-muted-foreground">HTTP {d.responseCode}</span> : <span className="text-muted-foreground">—</span>}
                    {d.status === 'pending' && d.nextAt && <div className="mt-0.5 text-xs text-muted-foreground">下次重试 {fmtTime(d.nextAt)}</div>}
                  </TableCell>
                  <TableCell className="w-px whitespace-nowrap text-right" onClick={e => e.stopPropagation()}>
                    {canRetry(d) && <Button variant="outline" size="sm" onClick={() => setRetrying(d)}><Icon name="undo" size={13} />重试</Button>}
                  </TableCell>
                </TableRow>
                {isOpen && <TableRow className="bg-muted/40 hover:bg-muted/40">
                  <TableCell colSpan={7} className="px-5 pb-5 pt-1">
                    <div className="space-y-4 rounded-lg border bg-background p-4">
                      <KV items={[
                        ['投递 ID', <span className="font-mono">{d.id}<span className="ml-1 font-sans text-muted-foreground">（请求头 X-Dbollo-Delivery，重试时不变，可用来去重）</span></span>],
                        ['进度', attemptsText(d)],
                        ['最近一次', <span className="break-all font-mono text-[12.5px]">{d.lastStatus || '还没有发出'}</span>],
                        ['更新于', fmtTime(d.updatedAt)],
                      ]} />
                      {d.payload && <CodeBlock>{JSON.stringify(d.payload, null, 2)}</CodeBlock>}
                    </div>
                  </TableCell>
                </TableRow>}
              </Fragment>
            )
          })}</TableBody>
        </Table>
      )}
      {more && <div className="flex justify-center border-t p-4"><Button variant="outline" onClick={() => loadMore().catch(e => setErr(e.message))}>加载更多</Button></div>}
      {retrying && <Confirm title="重新投递这条 Webhook？" okText="重新投递"
        body={<>会用原来的内容和同一个投递 ID 再发一次到 <code className="rounded bg-muted px-1 py-0.5 font-mono text-[12.5px] text-foreground">{retrying.hookUrl}</code>。{retrying.attempts >= retrying.maxAttempts ? '这次只试一次，失败了不会再自动重试。' : '没成功的话会接着按原来的间隔自动重试。'}</>}
        onOk={() => run(() => post(`/api/apps/${enc(app)}/webhook-deliveries/${retrying.id}/retry`), '已重新排队，几秒内会投递').then(() => setTimeout(() => setTick(t => t + 1), 1500))}
        onClose={() => setRetrying(null)} />}
    </Card>
  )
}
