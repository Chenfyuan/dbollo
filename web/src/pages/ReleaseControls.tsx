import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { ApiError, del, enc, Env, Freeze, get, post, put, ReleasePolicy, Schedule, ScheduleStatus, Window } from '../api'
import { Topbar, useSession } from '../App'
import { Banner, Confirm, Content, DiffView, Empty, Field, fmtTime, Icon, KV, Modal, PageHeader, Segmented, Tag, useAction, useLoad } from '../ui'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Card, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'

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
    <div className="space-y-6">
      <Card>
        <CardHeader className="pb-4">
          <CardTitle className="text-base">发布窗口</CardTitle>
          <CardDescription className="leading-relaxed">设置后，这个环境只能在窗口内发布、回滚和灰度转全量；窗口外负责人可以填写原因紧急发布。没有设置窗口的环境随时可以发布。</CardDescription>
        </CardHeader>
        <div className="border-t">
          {envs.data?.map(e => <EnvPolicy key={e.name} app={app} env={e.name} isOwner={isOwner} />)}
        </div>
      </Card>
      <Card className="overflow-hidden">
        <CardHeader className="flex-row items-start gap-4 space-y-0 pb-4">
          <div className="min-w-0 space-y-1.5">
            <CardTitle className="text-base">变更冻结</CardTitle>
            <CardDescription className="leading-relaxed">冻结期间不能发布（包括定时发布），适合大促、节假日封版。全局冻结由管理员在「发布管控」页设置。</CardDescription>
          </div>
          {isOwner && <Button variant="outline" size="sm" className="ml-auto shrink-0" onClick={() => setAdding(true)}><Icon name="plus" size={13} />新建冻结</Button>}
        </CardHeader>
        <div className="border-t"><FreezeTable list={freezes.data} canCancel={isOwner} onChanged={freezes.reload} /></div>
      </Card>
      {adding && <FreezeModal app={app} envs={envs.data || []} onClose={() => setAdding(false)} onDone={freezes.reload} />}
    </div>
  )
}

function EnvPolicy({ app, env, isOwner }: { app: string; env: string; isOwner: boolean }) {
  const pol = useLoad(() => get<ReleasePolicy>(`/api/apps/${enc(app)}/envs/${enc(env)}/release-policy`), [app, env])
  const [edit, setEdit] = useState(false)
  const p = pol.data
  return (
    <div className="flex items-center gap-4 border-b px-6 py-3.5 last:border-b-0">
      <span className="w-[70px] shrink-0 font-mono text-sm font-semibold">{env}</span>
      <span className="min-w-0 flex-1 text-sm">{!p ? '' : p.windows.length ? <>{p.windows.map(windowText).join('；')} <span className="text-muted-foreground">（{p.tz}）</span></> : <span className="text-muted-foreground">不限制</span>}</span>
      {isOwner && <Button variant="ghost" size="sm" className="shrink-0" onClick={() => setEdit(true)}><Icon name="edit" size={13} />设置</Button>}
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
    <Modal wide title={`${env} 的发布窗口`} onClose={onClose} footer={<><Button variant="outline" onClick={onClose}>取消</Button><Button disabled={busy} onClick={save}>保存</Button></>}>
      <Field label="时区"><Input className="max-w-[260px] font-mono" value={tz} onChange={e => setTz(e.target.value.trim())} placeholder="Asia/Shanghai" /></Field>
      <div className="space-y-2">
        {wins.length === 0 && <div className="rounded-lg border border-dashed px-4 py-6 text-center text-sm text-muted-foreground">没有窗口：这个环境随时可以发布。</div>}
        {wins.map((w, i) => (
          <div key={i} className="flex flex-wrap items-center gap-3 rounded-lg border bg-muted/30 p-3">
            <div className="inline-flex gap-1">{dayNames.map((n, d) => {
              const on = w.days.includes(d + 1)
              return <button key={d} type="button" aria-pressed={on}
                className={cn('size-8 rounded-md border text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring',
                  on ? 'border-primary bg-primary text-primary-foreground shadow-sm' : 'border-input bg-background text-muted-foreground hover:bg-accent hover:text-accent-foreground')}
                onClick={() => upd(i, { days: on ? w.days.filter(x => x !== d + 1) : [...w.days, d + 1].sort() })}>{n}</button>
            })}</div>
            <Input type="time" className="w-[120px]" value={w.start} onChange={e => upd(i, { start: e.target.value })} />
            <span className="text-sm text-muted-foreground">到</span>
            <Input className="w-[90px] font-mono" value={w.end} onChange={e => upd(i, { end: e.target.value })} placeholder="18:00" />
            {w.end && w.end <= w.start && <Tag>跨天</Tag>}
            <Button variant="ghost-destructive" size="icon-sm" className="ml-auto" title="删除" onClick={() => setWins(wins.filter((_, j) => j !== i))}><Icon name="trash" size={14} /></Button>
          </div>
        ))}
      </div>
      <Button variant="outline" size="sm" className="mt-3" onClick={() => setWins([...wins, { days: [1, 2, 3, 4, 5], start: '10:00', end: '18:00' }])}><Icon name="plus" size={13} />添加窗口</Button>
      <p className="mt-4 text-xs leading-relaxed text-muted-foreground">结束时间早于开始时间表示跨天，例如周五 22:00 到 02:00 包含周六凌晨。结束时间可以写 24:00。</p>
      {err && <Banner tone="red" className="mb-0 mt-4">{err}</Banner>}
    </Modal>
  )
}

function FreezeTable({ list, canCancel, onChanged, showApp }: { list: Freeze[] | null; canCancel: boolean | ((f: Freeze) => boolean); onChanged: () => void; showApp?: boolean }) {
  const [cancel, setCancel] = useState<Freeze | null>(null)
  const { run } = useAction()
  if (!list) return null
  if (!list.length) return <Empty icon="lock" title="没有冻结" />
  const can = (f: Freeze) => (typeof canCancel === 'function' ? canCancel(f) : canCancel)
  const now = Date.now()
  return (
    <>
      <Table>
        <TableHeader><TableRow className="hover:bg-transparent">{showApp && <TableHead className="pl-5">范围</TableHead>}<TableHead className={cn(!showApp && 'pl-5')}>环境</TableHead><TableHead>时间</TableHead><TableHead>原因</TableHead><TableHead>状态</TableHead><TableHead className="w-px" /></TableRow></TableHeader>
        <TableBody>{list.map(f => {
          const over = new Date(f.endAt).getTime() <= now
          return (
            <TableRow key={f.id}>
              {showApp && <TableCell className="pl-5">{f.app ? <Link to={`/apps/${f.app}/settings`} className="font-mono text-[13px] font-medium hover:underline">{f.app}</Link> : <Tag tone="red">全局</Tag>}</TableCell>}
              <TableCell className={cn('font-mono text-[13px]', !showApp && 'pl-5')}>{f.env || '全部'}</TableCell>
              <TableCell className="whitespace-nowrap text-[13px] tabular-nums">{fmtTime(f.startAt)} <span className="text-muted-foreground">→</span> {fmtTime(f.endAt)}</TableCell>
              <TableCell>{f.reason}<div className="mt-0.5 text-xs text-muted-foreground">{f.createdBy}</div></TableCell>
              <TableCell>{f.cancelledBy ? <Tag>已取消</Tag> : f.active ? <Tag tone="red">冻结中</Tag> : over ? <Tag>已结束</Tag> : <Tag tone="amber">未开始</Tag>}</TableCell>
              <TableCell className="w-px whitespace-nowrap pr-5 text-right">{can(f) && !f.cancelledBy && !over && <Button variant="ghost" size="sm" onClick={() => setCancel(f)}>取消</Button>}</TableCell>
            </TableRow>
          )
        })}</TableBody>
      </Table>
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
    <Modal title={app ? '新建变更冻结' : '新建全局冻结'} onClose={onClose} footer={<><Button variant="outline" onClick={onClose}>取消</Button><Button disabled={busy || !reason.trim()} onClick={save}>创建</Button></>}>
      {!app && <Banner tone="red">全局冻结对所有应用生效，期间只有管理员可以紧急发布。</Banner>}
      <Field label="环境"><NativeSelect value={env} onChange={e => setEnv(e.target.value)}><option value="">全部环境</option>{envs.map(e => <option key={e.name} value={e.name}>{e.name}</option>)}</NativeSelect></Field>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="开始"><Input type="datetime-local" value={start} onChange={e => setStart(e.target.value)} /></Field>
        <Field label="结束"><Input type="datetime-local" value={end} onChange={e => setEnd(e.target.value)} /></Field>
      </div>
      <Field label="原因"><Input value={reason} onChange={e => setReason(e.target.value)} placeholder="例如：双十二大促封版" /></Field>
      {err && <Banner tone="red" className="mb-0">{err}</Banner>}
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
      <Content>
        <PageHeader title="发布管控" description="定时发布、变更冻结一览。发布窗口在各应用的「应用设置 → 发布管控」里按环境设置。" />
        <div className="space-y-6">
          <Card className="overflow-hidden">
            <div className="flex flex-wrap items-center gap-3 border-b px-5 py-3.5">
              <Icon name="lock" className="text-muted-foreground" /><h3 className="font-semibold">变更冻结</h3>
              {me.admin && <div className="ml-auto flex gap-2"><Button variant="outline" size="sm" onClick={() => setAdding(true)}><Icon name="plus" size={13} />新建全局冻结</Button></div>}
            </div>
            <FreezeTable list={freezes.data} showApp canCancel={f => (f.app ? false : me.admin)} onChanged={freezes.reload} />
          </Card>
          <Card className="overflow-hidden">
            <div className="flex flex-wrap items-center gap-3 border-b px-5 py-3.5">
              <Icon name="clock" className="text-muted-foreground" /><h3 className="font-semibold">定时发布</h3>
              <div className="ml-auto flex gap-2">
                <Segmented<string> size="sm" value={status} onChange={setStatus} options={[['pending', '等待执行'], ['done', '已发布'], ['failed', '未发布'], ['', '全部']]} />
              </div>
            </div>
            {schedules.data && !schedules.data.length ? <Empty icon="clock" title="没有定时发布" /> : (
              <Table>
                <TableHeader><TableRow className="hover:bg-transparent"><TableHead className="pl-5">发布</TableHead><TableHead>位置</TableHead><TableHead>执行时间</TableHead><TableHead className="pr-5">状态</TableHead></TableRow></TableHeader>
                <TableBody>{schedules.data?.map(x => (
                  <TableRow key={x.id} className="cursor-pointer" onClick={() => setOpen(x.id)}>
                    <TableCell className="pl-5"><div className="font-medium">{x.title || '未命名发布'}</div><div className="mt-0.5 text-xs text-muted-foreground">{x.createdBy}{x.requestId ? ` · 来自审批 #${x.requestId}` : ''}</div></TableCell>
                    <TableCell className="font-mono text-[12.5px]">{x.scope.app}<div className="text-muted-foreground">{x.scope.env} / {x.scope.cluster} / {x.scope.namespace}</div></TableCell>
                    <TableCell className="whitespace-nowrap tabular-nums">{fmtTime(x.runAt)}</TableCell>
                    <TableCell className="pr-5"><Tag tone={scheduleStatus[x.status][1]}>{scheduleStatus[x.status][0]}</Tag>{x.message && <div className="mt-1 max-w-[260px] text-xs text-muted-foreground">{x.message}</div>}</TableCell>
                  </TableRow>))}</TableBody>
              </Table>
            )}
          </Card>
        </div>
      </Content>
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
      <Button variant="destructive" disabled={busy} onClick={() => run(() => post(`/api/schedules/${id}/cancel`), '定时发布已取消').then(() => { onDone(); q.reload() })}>取消定时发布</Button></> : undefined}>
      {x && <>
        <KV className="mb-6" items={[
          ['状态', <><Tag tone={scheduleStatus[x.status][1]}>{scheduleStatus[x.status][0]}</Tag>{x.message && <span className="text-muted-foreground"> · {x.message}</span>}</>],
          ['位置', <Link className="font-mono text-[13px] font-medium hover:underline" to={`/apps/${x.scope.app}?env=${x.scope.env}&cluster=${x.scope.cluster}&ns=${x.scope.namespace}`}>{x.scope.app} / {x.scope.env} / {x.scope.cluster} / {x.scope.namespace}</Link>],
          ['执行时间', fmtTime(x.runAt)],
          ['创建人', `${x.createdBy} · ${fmtTime(x.createdAt)}`],
          !!x.comment && ['说明', x.comment],
          !!x.grayStrategy && ['灰度处理', x.grayStrategy === 'end' ? '结束灰度' : '保留灰度'],
        ]} />
        <h3 className="mb-3 text-base font-semibold">要发布的改动</h3>
        <DiffView changes={x.changes || []} />
      </>}
    </Modal>
  )
}
