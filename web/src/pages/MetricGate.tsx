import { ReactNode, useEffect, useState } from 'react'
import { ApiError, GateEval, GateResult, get, MetricCheck, MetricGate, Override, post, put, Rollout, RolloutState, State } from '../api'
import { Banner, Confirm, Field, FieldGroup, fmtTime, Icon, Modal, Tag, timeAgo, useAction, useLoad } from '../ui'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { Skeleton } from '@/components/ui/skeleton'
import { Switch } from '@/components/ui/switch'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { Textarea } from '@/components/ui/textarea'
import { EmergencyFields } from './NamespacePanel'

// ---------- shared text ----------

export const resultName: Record<string, [string, string]> = {
  pass: ['通过', 'green'], fail: ['失败', 'red'], unknown: ['不确定', 'amber'], '': ['还没评估', 'gray'],
}
export const rolloutStatusName: Record<string, [string, string]> = {
  running: ['进行中', 'blue'], paused: ['已暂停', 'amber'], succeeded: ['已自动全量', 'green'], aborted: ['已自动撤销', 'red'], ended: ['已结束', 'gray'],
}
const actionName: Record<string, string> = { abort: '撤销灰度', pause: '暂停', 'unknown-pause': '拿不到指标，暂停', step: '放量', promote: '全量', hold: '等待发布窗口' }

export function stepsText(steps: number[]) { return steps.map(s => s + '%').join(' → ') }
const fmtNum = (v?: number) => v === undefined ? '—' : Math.abs(v) >= 1000 || Number.isInteger(v) ? String(v) : v.toPrecision(4).replace(/\.?0+$/, '')
const fmtSec = (s: number) => s >= 3600 ? `${+(s / 3600).toFixed(1)} 小时` : s >= 60 ? `${+(s / 60).toFixed(1)} 分钟` : `${s} 秒`

/** One line for the gray banner: what the gate or the rollout is doing. */
export function rolloutLine(r?: Rollout | null) {
  if (!r) return null
  if (r.mode === 'auto') {
    const next = r.steps[r.step + 1]
    if (r.status === 'running') return `自动放量中：当前 ${r.percent}%${next ? `，观察通过后${next === 100 ? '全量' : '放量到 ' + next + '%'}` : ''}`
    if (r.status === 'paused') return `自动放量已暂停：${r.message || '等人工处理'}`
  }
  if (r.status === 'paused') return `指标门禁判定失败：${r.message}`
  return r.lastResult ? `指标门禁：最近一次${resultName[r.lastResult][0]}` : '指标门禁在观察这次灰度'
}

// ---------- the gray tab's gate section ----------

export function GateSection({ s, base, onChanged }: { s: State; base: string; onChanged: () => void }) {
  const st = useLoad(() => get<RolloutState>(base + '/rollout'), [base, s.gray?.id, s.gray?.releaseId, s.rollout?.status, s.rollout?.step])
  // the leader evaluates in the background: refresh while something is live
  const live = !!st.data?.rollout && (st.data.rollout.status === 'running' || st.data.rollout.status === 'paused')
  useEffect(() => {
    if (!live) return
    const t = setInterval(() => { st.reload(); onChanged() }, 5000)
    return () => clearInterval(t)
  }, [live, base]) // eslint-disable-line
  if (st.error) return <Banner tone="red" className="mt-6">{st.error}</Banner>
  if (!st.data) return <Skeleton className="mt-6 h-40 rounded-lg" />
  const d = st.data
  return (
    <div className="mt-6 space-y-6">
      {s.gray && <RolloutCard s={s} d={d} base={base} onChanged={() => { st.reload(); onChanged() }} />}
      {!s.gray && d.rollout && <LastRollout r={d.rollout} evals={d.evals} />}
      <GateSettings d={d} base={base} env={s.scope.env} onSaved={st.reload} />
    </div>
  )
}

function Card2({ title, desc, actions, children, className }: { title: ReactNode; desc?: ReactNode; actions?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <div className={cn('rounded-lg border p-4', className)}>
      <div className="mb-3 flex flex-wrap items-start gap-3">
        <div className="min-w-0 flex-1">
          <h3 className="flex items-center gap-2 text-sm font-semibold">{title}</h3>
          {desc && <div className="mt-1 text-sm text-muted-foreground">{desc}</div>}
        </div>
        {actions && <div className="flex shrink-0 flex-wrap gap-2">{actions}</div>}
      </div>
      {children}
    </div>
  )
}

function RolloutCard({ s, d, base, onChanged }: { s: State; d: RolloutState; base: string; onChanged: () => void }) {
  const r = d.rollout
  const [starting, setStarting] = useState(false)
  const [stopping, setStopping] = useState(false)
  const { busy, run } = useAction()
  const canEdit = s.role === 'owner' || s.role === 'editor'
  const act = (a: string, msg: string) => run(() => post(`${base}/rollout/${a}`), msg).then(onChanged)
  const auto = r?.mode === 'auto'
  const gateOn = d.gate.enabled
  let actions: ReactNode = null
  if (canEdit && gateOn) {
    if (!auto) actions = <Button disabled={!d.canDrive} title={d.canDrive ? undefined : '这个命名空间发布需要审批，只有应用负责人可以开启自动放量'} onClick={() => setStarting(true)}><Icon name="play" />开始自动放量</Button>
    else if (r?.status === 'running') actions = <>
      <Button variant="outline" disabled={busy} onClick={() => act('pause', '自动放量已暂停')}><Icon name="pause" />暂停</Button>
      <Button variant="outline" onClick={() => setStopping(true)}><Icon name="stop" />停止自动放量</Button></>
    else if (r?.status === 'paused') actions = <>
      <Button disabled={busy || !d.canDrive} onClick={() => act('resume', '自动放量已继续')}><Icon name="play" />继续</Button>
      <Button variant="outline" onClick={() => setStopping(true)}><Icon name="stop" />停止自动放量</Button></>
  } else if (canEdit && r?.status === 'paused' && !auto) {
    actions = <Button variant="outline" disabled={busy} onClick={() => act('resume', '门禁继续观察')}>知道了，继续观察</Button>
  }
  return (
    <Card2 title={<><Icon name="gauge" size={15} />指标门禁和自动放量{r && <Tag tone={rolloutStatusName[r.status][1]}>{auto ? rolloutStatusName[r.status][0] : r.status === 'paused' ? '判定失败' : '观察中'}</Tag>}</>}
      desc={!gateOn ? `${s.scope.env} 环境还没有启用指标门禁，在下面配置好后，灰度期间会按指标自动判断，也可以开启自动放量。`
        : !r ? '门禁会在几秒内开始观察这次灰度。'
        : auto ? `按 ${stepsText(r.steps)} 放量，每步观察 ${fmtSec(r.observe)}，至少 ${r.minPasses} 次判定通过才进入下一步。`
        : '门禁在观察这次灰度，判定失败时按设置撤销或暂停。开启自动放量后会按步骤逐步扩大到全量。'}
      actions={actions}>
      {r && auto && <Steps r={r} />}
      {r?.message && <Banner tone={r.status === 'paused' ? 'amber' : 'blue'} className="mb-3">{r.message}</Banner>}
      {r && <LatestEval r={r} ev={d.evals[0]} />}
      {d.evals.length > 0 && <EvalHistory evals={d.evals} />}
      {starting && <StartModal s={s} d={d} base={base} onClose={() => setStarting(false)} onDone={onChanged} />}
      {stopping && <Confirm title="停止自动放量？" body={`灰度保持在 ${s.gray?.rules.percent}% 不再自动扩大，门禁继续观察。之后可以手动调整、全量或撤销。`} okText="停止"
        onOk={() => act('stop', '已停止自动放量')} onClose={() => setStopping(false)} />}
    </Card2>
  )
}

function Steps({ r }: { r: Rollout }) {
  const done = r.status === 'succeeded'
  return (
    <div className="mb-4">
      <ol className="flex flex-wrap items-center gap-1.5">
        {r.steps.map((p, i) => {
          const state = done || i < r.step ? 'done' : i === r.step ? 'current' : 'todo'
          return (
            <li key={i} className="flex items-center gap-1.5">
              {i > 0 && <span className={cn('h-px w-6 sm:w-10', state === 'todo' ? 'bg-border' : 'bg-foreground/60')} />}
              <span className={cn('rounded-full border px-2.5 py-0.5 font-mono text-xs tabular-nums',
                state === 'done' && 'border-transparent bg-foreground text-background',
                state === 'current' && 'border-amber-500 bg-amber-50 font-semibold text-amber-800 dark:bg-amber-950/40 dark:text-amber-300',
                state === 'todo' && 'text-muted-foreground')}>{p === 100 ? '全量' : p + '%'}</span>
            </li>
          )
        })}
      </ol>
      {r.status === 'running' && r.nextStepAt && (
        <div className="mt-2 text-xs text-muted-foreground">
          这一步从 {fmtTime(r.stepStartedAt)} 开始，已通过 {r.passes}/{r.minPasses} 次；最早 {fmtTime(r.nextStepAt)} 进入下一步。
        </div>
      )}
    </div>
  )
}

function ResultTag({ r }: { r: GateResult | '' }) {
  const [t, tone] = resultName[r] || resultName['']
  return <Tag tone={tone}>{t}</Tag>
}

function LatestEval({ r, ev }: { r: Rollout; ev?: GateEval }) {
  if (!ev) return <div className="text-sm text-muted-foreground">还没有评估结果。</div>
  return (
    <div className="rounded-md border">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b px-3 py-2 text-sm">
        <span className="font-medium">最近一次判定</span><ResultTag r={ev.result} />
        <span className="text-muted-foreground">{timeAgo(ev.at)} · 灰度组 {ev.grayInstances} 个实例{r.fails > 0 ? ` · 已连续失败 ${r.fails} 次` : ''}{r.unknownSince ? ` · 从 ${fmtTime(r.unknownSince)} 起拿不到指标` : ''}</span>
      </div>
      <Table>
        <TableHeader><TableRow className="hover:bg-transparent"><TableHead className="pl-3">检查</TableHead><TableHead>当前值</TableHead><TableHead>要求</TableHead><TableHead className="pr-3">结果</TableHead></TableRow></TableHeader>
        <TableBody>{ev.checks.map(c => (
          <TableRow key={c.name}>
            <TableCell className="pl-3 font-medium">{c.name}</TableCell>
            <TableCell className="font-mono text-[13px] tabular-nums">{c.error && c.value === undefined ? <span className="font-sans text-muted-foreground">{c.error}</span> : fmtNum(c.value)}</TableCell>
            <TableCell className="font-mono text-[13px]">{c.op ? `${c.op} ${fmtNum(c.threshold)}` : c.name === '告警' ? '没有告警' : '—'}</TableCell>
            <TableCell className="pr-3"><ResultTag r={c.result} /></TableCell>
          </TableRow>))}</TableBody>
      </Table>
    </div>
  )
}

function EvalHistory({ evals }: { evals: GateEval[] }) {
  return (
    <details className="mt-3 text-sm">
      <summary className="cursor-pointer text-muted-foreground hover:text-foreground">最近 {evals.length} 次判定</summary>
      <ul className="mt-2 space-y-1">
        {evals.map(e => (
          <li key={e.id} className="flex flex-wrap items-center gap-2">
            <span className="w-36 shrink-0 font-mono text-xs text-muted-foreground">{fmtTime(e.at)}</span>
            <ResultTag r={e.result} />
            {e.action && <Tag tone="indigo">{actionName[e.action] || e.action}</Tag>}
            <span className="text-xs text-muted-foreground">{e.checks.map(c => `${c.name} ${c.value !== undefined ? fmtNum(c.value) : c.error || '—'}`).join('；')}</span>
          </li>))}
      </ul>
    </details>
  )
}

function LastRollout({ r, evals }: { r: Rollout; evals: GateEval[] }) {
  return (
    <Card2 title={<><Icon name="gauge" size={15} />上一次灰度 v{r.version}<Tag tone={rolloutStatusName[r.status][1]}>{rolloutStatusName[r.status][0]}</Tag></>}
      desc={`${r.mode === 'auto' ? '自动放量 ' + stepsText(r.steps) : '指标门禁观察'} · 结束于 ${timeAgo(r.updatedAt)}`}>
      {r.message && <Banner tone={r.status === 'aborted' ? 'red' : 'blue'} className="mb-3">{r.message}</Banner>}
      <LatestEval r={r} ev={evals[0]} />
      {evals.length > 0 && <EvalHistory evals={evals} />}
    </Card2>
  )
}

function StartModal({ s, d, base, onClose, onDone }: { s: State; d: RolloutState; base: string; onClose: () => void; onDone: () => void }) {
  const [steps, setSteps] = useState(d.gate.steps.join(', '))
  const [observe, setObserve] = useState(String(d.gate.observe))
  const [ov, setOv] = useState<Override>({})
  const [gate, setGate] = useState(s.gate)
  const [err, setErr] = useState('')
  const { busy, run } = useAction()
  const parsed = steps.split(/[,，\s→]+/).filter(Boolean).map(Number)
  const blocked = !!gate && !gate.open && !(ov.emergency && ov.emergencyReason?.trim())
  return (
    <Modal title="开始自动放量" onClose={onClose}
      description={`灰度 v${s.gray?.version} 现在是 ${s.gray?.rules.percent}%，开始后马上调到第一步，之后每一步观察通过才继续，最后一步自动全量。`}
      footer={<><Button variant="outline" onClick={onClose}>取消</Button>
        <Button disabled={busy || blocked} onClick={() => { setErr(''); run(() => post(base + '/rollout', { steps: parsed, observe: Number(observe), ...ov }), '自动放量已开始').then(() => { onDone(); onClose() }).catch(e => { if (e instanceof ApiError) { if (e.gate) setGate(e.gate); else setErr(e.message) } }) }}><Icon name="play" />开始</Button></>}>
      <Field label="放量步骤（%）" hint={<>用逗号分隔，最后一步是 100。当前：{parsed.every(n => n > 0) ? stepsText(parsed) : '格式不对'}</>}><Input value={steps} onChange={e => setSteps(e.target.value)} className="font-mono" /></Field>
      <Field label="每步观察时间（秒）" hint={`默认 ${d.gate.observe} 秒；观察期内至少 ${d.gate.minPasses} 次判定通过、且最近一次通过才进入下一步。`}><Input type="number" min={10} value={observe} onChange={e => setObserve(e.target.value)} /></Field>
      <Banner tone="blue">指标连续 {d.gate.failAfter} 次判定失败会{d.gate.onFail === 'abort' ? '自动撤销灰度' : '暂停放量'}；拿不到指标超过 {fmtSec(d.gate.unknownTimeout)} 会暂停，交给人判断。发布窗口外和冻结期间不会放量。</Banner>
      {err && <Banner tone="red">{err}</Banner>}
      <EmergencyFields gate={gate} value={ov} onChange={setOv} />
    </Modal>
  )
}

// ---------- gate settings ----------

const blankCheck = (): MetricCheck => ({ name: '', query: '', op: '<', threshold: 0 })
const example = 'sum(rate(http_requests_total{code=~"5..",pod=~"{{grayIDs}}"}[2m]))\n/ sum(rate(http_requests_total{pod=~"{{grayIDs}}"}[2m]))'

function GateSettings({ d, base, env, onSaved }: { d: RolloutState; base: string; env: string; onSaved: () => void }) {
  const [g, setG] = useState<MetricGate>(() => ({ ...d.gate, checks: d.gate.checks.length ? d.gate.checks : [] }))
  const [stepsText2, setStepsText2] = useState(d.gate.steps.join(', '))
  const [err, setErr] = useState('')
  const [test, setTest] = useState<GateEval | null>(null)
  const { busy, run } = useAction()
  const ro = !d.canEdit
  const set = (p: Partial<MetricGate>) => setG({ ...g, ...p })
  const setCheck = (i: number, p: Partial<MetricCheck>) => set({ checks: g.checks.map((c, j) => j === i ? { ...c, ...p } : c) })
  const body = () => ({ ...g, steps: stepsText2.split(/[,，\s→]+/).filter(Boolean).map(Number) })
  const num = (label: string, k: 'interval' | 'failAfter' | 'unknownTimeout' | 'observe' | 'minPasses', hint: string) => (
    <Field label={label} hint={hint} className="mb-0"><Input type="number" disabled={ro} value={g[k]} onChange={e => set({ [k]: Number(e.target.value) } as Partial<MetricGate>)} /></Field>
  )
  const noSource = d.sources.length === 0
  return (
    <Card2 title={<><Icon name="activity" size={15} />{env} 环境的指标门禁{g.enabled ? <Tag tone="green">已启用</Tag> : <Tag>未启用</Tag>}</>}
      desc={<>门禁对这个命名空间在 {env} 环境所有集群的灰度生效。{d.gate.updatedBy && <>由 {d.gate.updatedBy} 修改于 {timeAgo(d.gate.updatedAt)}。</>}{ro && '只有应用负责人可以修改。'}</>}
      actions={!ro && <label className="flex cursor-pointer items-center gap-2 text-sm"><Switch checked={g.enabled} onCheckedChange={v => set({ enabled: v })} />启用</label>}>
      {noSource && <Banner tone="amber">服务器上还没有配置指标来源，指标检查暂时用不了，可以先只用告警判定。管理员设置 <code className="font-mono">DBOLLO_PROMETHEUS_URL</code> 或 <code className="font-mono">-metric-sources</code> 后重启即可。</Banner>}
      <FieldGroup label="指标检查" hint={<>每条查询要返回一个数（用 sum、max 等聚合）。可用变量：<code className="font-mono">{'{{grayIDs}}'}</code>、<code className="font-mono">{'{{stableIDs}}'}</code>（灰度组和其余实例的实例 ID，正则）、<code className="font-mono">{'{{grayIPs}}'}</code>、<code className="font-mono">{'{{stableIPs}}'}</code>、<code className="font-mono">{'{{app}}'}</code>、<code className="font-mono">{'{{env}}'}</code>、<code className="font-mono">{'{{cluster}}'}</code>、<code className="font-mono">{'{{namespace}}'}</code>。没有数据算“不确定”，不会放量也不会撤销。</>}>
        <div className="space-y-3">
          {g.checks.map((c, i) => (
            <div key={i} className="rounded-md border p-3">
              <div className="flex flex-wrap items-center gap-2">
                <Input disabled={ro} className="h-8 w-48" placeholder="名称，如 灰度 5xx 比例" value={c.name} onChange={e => setCheck(i, { name: e.target.value })} />
                <span className="text-sm text-muted-foreground">要保持</span>
                <NativeSelect disabled={ro} wrapperClassName="w-20" className="h-8 font-mono" value={c.op} onChange={e => setCheck(i, { op: e.target.value as MetricCheck['op'] })}>{['<', '<=', '>', '>='].map(o => <option key={o}>{o}</option>)}</NativeSelect>
                <Input disabled={ro} type="number" step="any" className="h-8 w-28 font-mono" value={c.threshold} onChange={e => setCheck(i, { threshold: Number(e.target.value) })} />
                {!ro && <Button variant="ghost" size="sm" className="ml-auto h-8" onClick={() => set({ checks: g.checks.filter((_, j) => j !== i) })}><Icon name="trash" size={14} />删除</Button>}
              </div>
              <Textarea disabled={ro} className="mt-2 min-h-[64px] font-mono text-[13px]" spellCheck={false} placeholder={example} value={c.query} onChange={e => setCheck(i, { query: e.target.value })} />
            </div>))}
          {!ro && <Button variant="outline" size="sm" disabled={g.checks.length >= 10} onClick={() => set({ checks: [...g.checks, blankCheck()] })}><Icon name="plus" size={14} />添加检查</Button>}
        </div>
      </FieldGroup>
      {!noSource && d.sources.length > 1 && <Field label="指标来源"><NativeSelect disabled={ro} value={g.source} onChange={e => set({ source: e.target.value })}>{d.sources.map(x => <option key={x.name} value={x.name}>{x.name}（{x.kind}）</option>)}</NativeSelect></Field>}
      <label className={cn('mb-4 flex items-start gap-2.5 rounded-lg border p-3.5 text-sm', ro ? 'opacity-70' : 'cursor-pointer hover:bg-muted/40')}>
        <Switch className="mt-0.5" disabled={ro} checked={g.alerts} onCheckedChange={v => set({ alerts: v })} />
        <span><span className="font-medium">告警判定</span> <span className="text-muted-foreground">· Alertmanager 把带 <code className="font-mono">dbollo_env="{env}"</code>、<code className="font-mono">dbollo_namespace</code> 标签的告警发到 <code className="font-mono">/api/alerts</code>（用应用的 alerts 令牌），告警期间判定失败。</span></span>
      </label>
      <div className="grid gap-4 sm:grid-cols-3">
        {num('评估间隔（秒）', 'interval', '5 到 3600')}
        {num('连续失败几次才动作', 'failAfter', '避免偶发抖动')}
        {num('拿不到指标多久暂停（秒）', 'unknownTimeout', '只暂停自动放量，不撤销')}
      </div>
      <FieldGroup label="判定失败后" className="mt-4">
        <RadioGroup disabled={ro} value={g.onFail} onValueChange={v => set({ onFail: v as MetricGate['onFail'] })} className="gap-2">
          {([['abort', '撤销灰度', '灰度实例马上回到线上版本（推荐）'], ['pause', '暂停', '灰度保持不变，等人处理']] as const).map(([v, t, h]) => (
            <label key={v} className="flex cursor-pointer items-center gap-2 text-sm"><RadioGroupItem value={v} /><span className="font-medium">{t}</span><span className="text-muted-foreground">· {h}</span></label>))}
        </RadioGroup>
      </FieldGroup>
      <div className="mt-4 grid gap-4 sm:grid-cols-3">
        <Field label="默认放量步骤（%）" hint="开启自动放量时可以改" className="mb-0"><Input disabled={ro} className="font-mono" value={stepsText2} onChange={e => setStepsText2(e.target.value)} /></Field>
        {num('每步观察（秒）', 'observe', '默认 300')}
        {num('每步至少通过几次', 'minPasses', '默认 2')}
      </div>
      {err && <Banner tone="red" className="mt-4">{err}</Banner>}
      {test && <div className="mt-4"><div className="mb-2 text-sm font-medium">试运行结果（不会改动灰度）</div><TestResult ev={test} /></div>}
      {!ro && (
        <div className="mt-5 flex flex-wrap justify-end gap-2 border-t pt-4">
          <Button variant="outline" disabled={busy || (!g.checks.length && !g.alerts)} onClick={() => { setErr(''); run(() => post<GateEval>(base + '/metric-gate/test', body())).then(x => x && setTest(x)).catch(e => e instanceof ApiError && setErr(e.message)) }}>试运行</Button>
          <Button disabled={busy} onClick={() => { setErr(''); run(() => put<MetricGate>(base + '/metric-gate', body()), '指标门禁已保存').then(x => { if (x) { setG(x); setStepsText2(x.steps.join(', ')) } onSaved() }).catch(e => e instanceof ApiError && setErr(e.message)) }}>保存</Button>
        </div>
      )}
    </Card2>
  )
}

function TestResult({ ev }: { ev: GateEval }) {
  return (
    <div className="rounded-md border text-sm">
      <div className="flex items-center gap-2 border-b px-3 py-2"><ResultTag r={ev.result} /><span className="text-muted-foreground">灰度组 {ev.grayInstances} 个实例</span></div>
      <ul className="divide-y">{ev.checks.map(c => (
        <li key={c.name} className="flex flex-wrap items-center gap-2 px-3 py-2">
          <span className="font-medium">{c.name}</span><ResultTag r={c.result} />
          <span className="font-mono text-[13px]">{c.value !== undefined ? fmtNum(c.value) : ''}{c.op ? ` ${c.op} ${fmtNum(c.threshold)}` : ''}</span>
          {c.error && <span className="text-muted-foreground">{c.error}</span>}
        </li>))}</ul>
    </div>
  )
}

