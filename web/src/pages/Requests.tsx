import { useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { ApiError, ChangeRequest, Gate, get, nsPath, Override, post, State } from '../api'
import { Topbar, useSession } from '../App'
import { Banner, Content, DiffView, Empty, Field, fmtTime, Icon, KV, Modal, PageHeader, Segmented, statusName, Tag, timeAgo, useAction, useLoad } from '../ui'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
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
      <Content>
        <PageHeader title="发布审批" description="开启「发布需要审批」的命名空间，改动要由另一位负责人批准后才会生效。" />
        <Segmented className="mb-4" value={status} onChange={k => setQ('status', k || '')} options={[['open', '待审批'], ['approved', '已通过'], ['rejected', '已驳回'], ['', '全部']] as const} />
        <Card>
          {list.data && !list.data.length ? <Empty icon="check" title={status === 'open' ? '没有待审批的发布' : '没有记录'} /> : (
            <Table>
              <TableHeader><TableRow><TableHead>申请</TableHead><TableHead>位置</TableHead><TableHead>提交人</TableHead><TableHead>状态</TableHead><TableHead>时间</TableHead></TableRow></TableHeader>
              <TableBody>{list.data?.map(r => (
                <TableRow key={r.id} className="cursor-pointer" onClick={() => setQ('id', String(r.id))}>
                  <TableCell>
                    <div className="font-medium"><span className="font-mono text-muted-foreground">#{r.id}</span> {r.title || '未命名发布'}</div>
                    {(r.gray || r.scheduledAt) && <div className="mt-1.5 flex flex-wrap gap-1.5">{r.gray && <Tag tone="amber">灰度：{grayText(r.gray)}</Tag>}{r.scheduledAt && <Tag tone="blue"><Icon name="clock" />定时 {fmtTime(r.scheduledAt)}</Tag>}</div>}
                  </TableCell>
                  <TableCell className="font-mono text-[12.5px]"><div className="font-medium">{r.scope.app}</div><div className="text-muted-foreground">{r.scope.env} / {r.scope.cluster} / {r.scope.namespace}</div></TableCell>
                  <TableCell>{r.author.startsWith('agent:') ? <><Tag tone="indigo" className="mr-1.5">Agent</Tag>{r.author.slice(6)}</> : r.author}</TableCell>
                  <TableCell><Tag tone={statusName[r.status][1]}>{statusName[r.status][0]}</Tag>{r.canReview && r.status === 'open' && <div className="mt-1.5 text-xs font-medium text-amber-600 dark:text-amber-400">等你审批</div>}</TableCell>
                  <TableCell className="whitespace-nowrap text-muted-foreground">{timeAgo(r.createdAt)}</TableCell>
                </TableRow>))}</TableBody>
            </Table>
          )}
        </Card>
      </Content>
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
      {x.author === me.user && <Button variant="outline" className="sm:mr-auto" disabled={busy} onClick={() => act('reject', '申请已撤回')}>撤回申请</Button>}
      {x.canReview && <>
        <Button variant="destructive-outline" disabled={busy} onClick={() => act('reject', '已驳回')}>驳回</Button>
        <Button disabled={busy || (blocked && now)} onClick={() => act('approve', now ? '已批准并发布' : '已批准，会按时发布')}><Icon name="check" />{now ? '批准并发布' : '批准并定时发布'}</Button>
      </>}
    </> : undefined}>
      {x && <>
        <KV className="mb-6" items={[
          ['状态', <Tag tone={statusName[x.status][1]}>{statusName[x.status][0]}</Tag>],
          ['位置', <Link to={`/apps/${x.scope.app}?env=${x.scope.env}&cluster=${x.scope.cluster}&ns=${x.scope.namespace}`} className="font-mono text-[13px] font-medium hover:underline">{x.scope.app} / {x.scope.env} / {x.scope.cluster} / {x.scope.namespace}</Link>],
          ['提交人', <>{x.author.startsWith('agent:') && <Tag tone="indigo" className="mr-1.5" title="由 AI Agent 通过 mcp:draft 令牌提交">Agent</Tag>}{x.author.startsWith('agent:') ? x.author.slice(6) : x.author} <span className="text-muted-foreground">· {fmtTime(x.createdAt)}</span></>],
          !!x.description && ['说明', x.description],
          !!x.gray && ['发布方式', <>灰度：{grayText(x.gray!)}</>],
          !!x.scheduledAt && ['发布时间', <>定时 {fmtTime(x.scheduledAt)}{x.status === 'approved' && x.scheduleId && !x.releaseId ? '（已排期）' : ''}</>],
          !!x.reviewer && ['审批人', <>{x.reviewer}{x.reviewComment && <span className="text-muted-foreground"> · “{x.reviewComment}”</span>}</>],
        ]} />
        {x.status === 'stale' && <Banner tone="amber">提交后草稿又被修改过，这个申请已失效，需要重新提交。</Banner>}
        <h3 className="mb-2.5 text-sm font-semibold">改动内容</h3>
        <DiffView changes={x.changes || []} />
        {reviewing && <Field label="审批意见" className="mt-5"><Input value={comment} onChange={e => setComment(e.target.value)} placeholder="可选" /></Field>}
        {reviewing && needStrategy && st.data?.gray && <GrayStrategy value={strategy} onChange={setStrategy} version={st.data.gray.version} />}
        {reviewing && now && <EmergencyFields gate={g} value={ov} onChange={setOv} />}
        {reviewing && !now && <div className="text-sm text-muted-foreground">批准后会在 {fmtTime(x.scheduledAt)} 发布。到点时会检查发布窗口和变更冻结，不满足就不发布并记录原因。</div>}
        {x.status === 'open' && !x.canReview && x.author === me.user && <div className="mt-4 text-sm text-muted-foreground">需要另一位应用负责人审批，你自己不能批准自己的申请。</div>}
        {err && <Banner tone="red" className="mb-0 mt-4">{err}</Banner>}
      </>}
    </Modal>
  )
}
