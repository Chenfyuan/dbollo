import { ReactNode, useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { ApiError, Change, del, enc, Gate, get, GrayRules, Explanation, Instance, Issue, isItemFormat, Item, KeyChange, nsPath, Override, post, PublishResult, put, Release, ReleaseTag, Scope, SecretExpiry, State } from '../api'
import { useSession } from '../App'
import { Banner, CodeBlock, Confirm, copy, DiffView, Empty, Field, FieldGroup, fmtTime, Icon, Issues, kindName, KV, Modal, Tag, timeAgo, useAction, useLoad, useToast } from '../ui'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { Skeleton } from '@/components/ui/skeleton'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Textarea } from '@/components/ui/textarea'
import { GateSection, rolloutLine } from './MetricGate'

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
  if (st.error) return <Card><Empty icon="alert" title={st.error} /></Card>
  if (!s) return <Skeleton className="h-[320px] rounded-xl" />
  const canEdit = s.role === 'owner' || s.role === 'editor'
  const isDoc = !isItemFormat(s.namespace.format)
  const reload = () => { st.reload(); refreshCounts() }

  return (
    <div className="min-w-0">
      {s.pendingRequest && (
        <Banner tone="amber" actions={<Button asChild size="sm" variant="outline"><Link to={`/requests?id=${s.pendingRequest.id}`}>查看申请</Link></Button>}>
          <b className="font-semibold">{s.pendingRequest.author}</b> 提交了发布申请「{s.pendingRequest.title || '未命名'}」，正在等待审批。
        </Banner>
      )}
      {s.gray && (
        <Banner tone="amber" actions={<Button size="sm" variant="outline" onClick={() => setTab('gray')}>管理灰度</Button>}>
          灰度中：<b className="font-semibold">v{s.gray.version}</b> 正在对 <b className="font-semibold">{grayText(s.gray.rules)}</b> 生效，已命中 {s.gray.instances} 个实例。
          {s.rollout && <span className="ml-1">{rolloutLine(s.rollout)}。</span>}
        </Banner>
      )}
      {s.schedule && <ScheduleBanner s={s} onChanged={reload} />}
      {s.gate && !s.gate.open && <Banner tone={s.gate.kind === 'freeze' ? 'red' : 'amber'}>{gateText(s.gate)}</Banner>}
      {s.link && (
        <Banner tone="indigo">
          继承 <Link className="font-semibold underline-offset-4 hover:underline" to={`/apps/${enc(s.link.app)}?env=${enc(scope.env)}&ns=${enc(scope.namespace)}`}>{s.link.app}</Link> 的公共配置{s.link.head ? ` v${s.link.head.version}` : '（还没有发布）'}。这里只写要覆盖的配置，没写的一直跟随公共配置。
        </Banner>
      )}
      {s.fallback && <Banner tone="blue">集群 <b className="font-semibold">{scope.cluster}</b> 还没有发布过这个命名空间，客户端当前读取的是 default 集群的配置。</Banner>}

      <Card className="overflow-hidden">
        <div className="flex flex-wrap items-start gap-4 px-5 pb-4 pt-5">
          <div className="min-w-[14rem] flex-1">
            <div className="flex flex-wrap items-center gap-2">
              <h2 className="mr-1 break-all font-mono text-lg font-semibold tracking-tight">{scope.namespace}</h2>
              <Tag className="font-mono">{s.namespace.format}</Tag>
              {s.namespace.public && <Tag tone="blue">公共</Tag>}
              {s.namespace.linkApp && <Tag tone="indigo">关联 {s.namespace.linkApp}</Tag>}
              {s.namespace.schema && <Tag tone="blue">{s.namespace.format === 'prompt' ? '已声明变量' : 'Schema 校验'}</Tag>}
              {s.namespace.requireApproval && <Tag tone="indigo">发布需审批</Tag>}
              {s.envProtected && <Tag tone="amber">受保护环境</Tag>}
            </div>
            <div className="mt-2.5 flex flex-wrap items-center gap-x-4 gap-y-1 text-sm text-muted-foreground">
              <span>线上版本 <span className="font-mono font-medium text-foreground">{s.head ? 'v' + s.head.version : '未发布'}</span></span>
              {s.head && <span>由 {s.head.createdBy} 发布于 {timeAgo(s.head.createdAt)}</span>}
              <span className="inline-flex items-center gap-1.5">
                <span className={cn('size-1.5 rounded-full', s.instances > 0 ? 'bg-emerald-500' : 'bg-muted-foreground/40')} />
                <span className="font-medium text-foreground tabular-nums">{s.instances}</span> 个实例在线
              </span>
              <span>{s.releases} 次发布</span>
              {s.namespace.public && <span title={(s.consumers || []).join('、')}><span className="font-medium text-foreground tabular-nums">{s.consumers?.length || 0}</span> 个应用关联</span>}
            </div>
            {s.namespace.description && <div className="mt-1.5 text-sm text-muted-foreground">{s.namespace.description}</div>}
          </div>
          {!canEdit && s.envProtected && (
            <div className="flex shrink-0 items-center gap-1.5 rounded-md border border-dashed px-3 py-1.5 text-sm text-muted-foreground" title="受保护环境只有应用负责人和被单独授权的成员能修改和发布">
              <Icon name="lock" size={14} />{s.scope.env} 只读，需要负责人授权才能修改
            </div>
          )}
          {canEdit && (
            <div className="flex shrink-0 flex-wrap items-center gap-2">
              {s.changes.length > 0 && <Button variant="outline" onClick={() => setDiscarding(true)}><Icon name="undo" />放弃修改</Button>}
              <Button disabled={!s.changes.length || !!s.pendingRequest} onClick={() => setPublishing(true)}>
                <Icon name="rocket" />{s.namespace.requireApproval ? '提交发布申请' : '发布'}
                {s.changes.length > 0 && <span className="ml-0.5 rounded bg-primary-foreground/15 px-1.5 text-xs tabular-nums">{s.changes.length}</span>}
              </Button>
            </div>
          )}
        </div>
        <Tabs value={tab} onValueChange={v => setTab(v as Tab)}>
          <TabsList className="h-auto w-full justify-start gap-1 overflow-x-auto rounded-none border-b bg-transparent p-0 px-3">
            {([['items', '配置', 'list'], ['history', '发布历史', 'history'], ['gray', '灰度', 'gray'], ['instances', '实例', 'server'], ['settings', '设置', 'settings']] as const).map(([k, l, i]) => (
              <TabsTrigger key={k} value={k}
                className="relative rounded-none border-b-2 border-transparent bg-transparent px-3 pb-2.5 pt-2 text-muted-foreground hover:text-foreground data-[state=active]:border-foreground data-[state=active]:bg-transparent data-[state=active]:text-foreground data-[state=active]:shadow-none focus-visible:bg-accent/60 focus-visible:ring-0 focus-visible:ring-offset-0">
                <Icon name={i} size={14} />{l}
                {k === 'gray' && s.gray && <span className="size-1.5 rounded-full bg-amber-500 dark:bg-amber-400" />}
              </TabsTrigger>
            ))}
          </TabsList>
        </Tabs>
        <div>
          {tab === 'items' && (isDoc ? <DocEditor s={s} base={base} canEdit={canEdit} onSaved={reload} /> : <ItemsTable s={s} base={base} canEdit={canEdit} onChanged={reload} />)}
          {tab === 'history' && <History s={s} base={base} canEdit={canEdit} onRolledBack={reload} />}
          {tab === 'gray' && <GrayPanel s={s} base={base} canEdit={canEdit} onChanged={reload} />}
          {tab === 'instances' && <Instances base={base} />}
          {tab === 'settings' && <Settings s={s} onChanged={() => { reload(); onNamespaceChanged() }} />}
        </div>
      </Card>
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

const accent = {
  added: 'shadow-[inset_3px_0_0_theme(colors.emerald.500)]',
  modified: 'shadow-[inset_3px_0_0_theme(colors.amber.500)]',
  deleted: 'shadow-[inset_3px_0_0_theme(colors.red.500)]',
}
const rowTint = {
  added: 'bg-emerald-50/50 hover:bg-emerald-50/80 dark:bg-emerald-950/20 dark:hover:bg-emerald-950/30',
  modified: 'bg-amber-50/50 hover:bg-amber-50/80 dark:bg-amber-950/20 dark:hover:bg-amber-950/30',
  deleted: 'bg-red-50/50 hover:bg-red-50/80 dark:bg-red-950/20 dark:hover:bg-red-950/30',
}
const Secret = () => <span className="tracking-widest text-muted-foreground">••••••</span>
/** The expiry state of a secret item, e.g. "12 天后到期". */
export function expiryText(e: SecretExpiry) {
  if (!e.expiresAt) return ''
  if (e.state === 'expired') return '已过期'
  return e.daysLeft <= 0 ? '今天到期' : `${e.daysLeft} 天后到期`
}
function ExpiryTag({ e }: { e: SecretExpiry }) {
  const tone = e.state === 'expired' ? 'red' : e.state === 'expiring' ? 'amber' : ''
  const rotated = e.rotatedAt ? `，最近轮换：${e.rotatedBy} · ${fmtTime(e.rotatedAt)}` : ''
  return <Tag tone={tone} title={`${e.expiresAt?.slice(0, 10)} 到期，提前 ${e.remindDays} 天提醒${rotated}`}><Icon name="clock" size={11} />{expiryText(e)}</Tag>
}

const EmptyStr = () => <span className="font-sans text-muted-foreground/70">（空字符串）</span>

// ---------- properties table ----------
function ItemsTable({ s, base, canEdit, onChanged }: { s: State; base: string; canEdit: boolean; onChanged: () => void }) {
  const [editing, setEditing] = useState<Item | 'new' | null>(null)
  const [textMode, setTextMode] = useState(false)
  const [filter, setFilter] = useState('')
  const [revealed, setRevealed] = useState<Record<string, string>>({})
  const [deleting, setDeleting] = useState<string | null>(null)
  const [historyOf, setHistoryOf] = useState<string | null>(null)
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
      <div className="flex flex-wrap items-center gap-3 border-b px-5 py-3">
        <div className="relative w-full max-w-xs">
          <Icon name="search" size={15} className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-muted-foreground" />
          <Input className="h-8 pl-8" placeholder="筛选 key、值或备注…" value={filter} onChange={e => setFilter(e.target.value)} />
        </div>
        <span className="text-sm text-muted-foreground">{s.items.length} 项{s.changes.length > 0 && <>，<span className="font-medium text-amber-600 dark:text-amber-400">{s.changes.length} 处未发布</span></>}</span>
        {canEdit && <div className="ml-auto flex gap-2">
          <Button size="sm" variant="outline" onClick={() => setTextMode(true)}><Icon name="code" />文本编辑</Button>
          <Button size="sm" onClick={() => setEditing('new')}><Icon name="plus" />新增配置</Button>
        </div>}
      </div>
      {s.issues.length > 0 && <div className="px-5 pt-4"><Issues issues={s.issues} /></div>}
      {s.items.length === 0 && !deleted.length && !inherited.length ? (
        <Empty icon="edit" title="还没有配置">{canEdit ? (s.namespace.format === 'prompt' ? '点击「新增配置」添加第一段 Prompt 模板，key 是模板名，值里可以用 {{变量}}。' : '点击「新增配置」添加第一项，或用文本编辑一次粘贴多行 properties。') : ''}</Empty>
      ) : (
        <Table>
          <TableHeader>
            <TableRow className="hover:bg-transparent">
              <TableHead className="w-[28%] pl-5">Key</TableHead><TableHead>Value</TableHead><TableHead className="w-[18%]">备注</TableHead><TableHead className="w-[130px]">最后修改</TableHead><TableHead className="w-px pr-5" />
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.map(i => {
              const c = changeOf[i.key]
              return (
                <TableRow key={i.key} className={cn(c && rowTint[c.type])}>
                  <TableCell className={cn('pl-5', c && accent[c.type])}>
                    <div className="break-all font-mono text-[13px] font-medium">{i.key}</div>
                    {(c || pubKeys.has(i.key)) && <div className="mt-1.5 flex flex-wrap gap-1">
                      {c && <Tag tone={c.type === 'added' ? 'green' : 'amber'}>{c.type === 'added' ? '新增' : '已修改'}</Tag>}
                      {pubKeys.has(i.key) && <Tag tone="indigo" title="覆盖了公共配置里的同名项">覆盖</Tag>}
                    </div>}
                    {i.expiry?.expiresAt && <div className="mt-1.5"><ExpiryTag e={i.expiry} /></div>}
                  </TableCell>
                  <TableCell>
                    {i.secret ? (
                      <div className="flex flex-wrap items-center gap-1.5 font-mono text-[13px]">
                        <Icon name="lock" size={13} className="text-muted-foreground" />
                        {revealed[i.key] !== undefined ? <span className="whitespace-pre-wrap break-all">{revealed[i.key]}</span> : <Secret />}
                        {canEdit && <Button variant="ghost" size="sm" className="h-7 px-2 font-sans text-muted-foreground" onClick={() => reveal(i.key)} title="查看会记入审计日志"><Icon name="eye" size={13} />{revealed[i.key] !== undefined ? '隐藏' : '查看'}</Button>}
                      </div>
                    ) : <div className="whitespace-pre-wrap break-all font-mono text-[13px]">{i.value || <EmptyStr />}</div>}
                    {s.namespace.format === 'prompt' && !i.secret && promptVars(i.value).length > 0 && <div className="mt-1.5 flex flex-wrap items-center gap-1 text-xs text-muted-foreground">变量{promptVars(i.value).map(v => <code key={v} className="rounded bg-muted px-1 font-mono">{v}</code>)}</div>}
                    {c?.type === 'modified' && !i.secret && <div className="mt-1 whitespace-pre-wrap break-all font-mono text-xs text-muted-foreground">线上：<del className="decoration-red-500/60">{c.old}</del></div>}
                  </TableCell>
                  <TableCell className="text-[13px] text-muted-foreground">{i.comment}</TableCell>
                  <TableCell className="text-xs text-muted-foreground"><div className="text-foreground/80">{i.updatedBy}</div>{timeAgo(i.updatedAt)}</TableCell>
                  <TableCell className="w-px whitespace-nowrap py-2 pr-5 text-right">
                    <Button variant="ghost" size="icon-sm" title="来源与修改历史" aria-label="来源与修改历史" onClick={() => setHistoryOf(i.key)}><Icon name="history" size={15} /></Button>
                    {canEdit && <>
                      <Button variant="ghost" size="icon-sm" title="编辑" aria-label="编辑" onClick={() => setEditing(i)}><Icon name="edit" size={15} /></Button>
                      <Button variant="ghost" size="icon-sm" className="hover:text-destructive" title="删除" aria-label="删除" onClick={() => setDeleting(i.key)}><Icon name="trash" size={15} /></Button>
                    </>}
                  </TableCell>
                </TableRow>
              )
            })}
            {inherited.map(i => (
              <TableRow key={'p-' + i.key} className="bg-muted/30 text-muted-foreground">
                <TableCell className="pl-5">
                  <div className="break-all font-mono text-[13px]">{i.key}</div>
                  <div className="mt-1.5"><Tag title={`来自 ${s.link?.app} 的公共配置`}>继承</Tag></div>
                </TableCell>
                <TableCell>{i.secret
                  ? <div className="flex items-center gap-1.5 font-mono text-[13px]"><Icon name="lock" size={13} /><Secret /></div>
                  : <div className="whitespace-pre-wrap break-all font-mono text-[13px]">{i.value || <EmptyStr />}</div>}</TableCell>
                <TableCell className="text-[13px]">{i.comment}</TableCell>
                <TableCell className="font-mono text-xs">{s.link?.app}</TableCell>
                {!canEdit && <TableCell />}
                {canEdit && <TableCell className="w-px whitespace-nowrap py-2 pr-5 text-right">
                  <Button variant="ghost" size="sm" className="h-7 px-2" title="在本应用写一个同名配置，发布后覆盖公共值" onClick={() => setEditing({ ...i, value: i.secret ? '' : i.value, comment: '', updatedBy: '', updatedAt: '', inherit: true } as any)}><Icon name="edit" size={13} />覆盖</Button>
                </TableCell>}
              </TableRow>
            ))}
            {deleted.map(d => (
              <TableRow key={'d-' + d.key} className={rowTint.deleted}>
                <TableCell className={cn('pl-5', accent.deleted)}>
                  <div className="break-all font-mono text-[13px] font-medium text-red-600 line-through dark:text-red-400">{d.key}</div>
                  <div className="mt-1.5"><Tag tone="red">待删除</Tag></div>
                </TableCell>
                <TableCell><div className="whitespace-pre-wrap break-all font-mono text-[13px] text-muted-foreground"><del>{d.old}</del></div></TableCell>
                <TableCell />
                <TableCell className="text-xs text-muted-foreground">发布后生效</TableCell>
                {!canEdit && <TableCell />}
                {canEdit && <TableCell className="w-px whitespace-nowrap py-2 pr-5 text-right">
                  <Button variant="ghost" size="sm" className="h-7 px-2" onClick={() => run(() => put(`${base}/items/${enc(d.key)}`, { value: d.old, secret: d.secret }), '已恢复').then(onChanged)} disabled={d.secret}><Icon name="undo" size={13} />恢复</Button>
                </TableCell>}
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      {editing && <ItemModal base={base} prompt={s.namespace.format === 'prompt'} item={editing === 'new' ? null : editing} override={editing !== 'new' && (editing as any).inherit} onClose={() => setEditing(null)} onSaved={onChanged} />}
      {historyOf && <KeyHistoryModal base={base} keyName={historyOf} onClose={() => setHistoryOf(null)} />}
      {deleting && <Confirm title={`删除 ${deleting}？`} body="删除会先进入草稿，发布后客户端才会看不到这个 key。" danger okText="删除"
        onOk={() => run(() => del(`${base}/items/${enc(deleting)}`)).then(onChanged)} onClose={() => setDeleting(null)} />}
    </>
  )
}

const changeType: Record<KeyChange['type'], [string, string]> = { added: ['新增', 'green'], modified: ['修改', 'amber'], deleted: ['删除', 'red'] }

/** Where a key's value comes from and the releases that changed it. */
export function KeyHistoryModal({ base, keyName, onClose }: { base: string; keyName: string; onClose: () => void }) {
  const ex = useLoad(() => get<Explanation>(`${base}/items/${enc(keyName)}/explain`), [base, keyName])
  const hist = useLoad(() => get<KeyChange[]>(`${base}/items/${enc(keyName)}/history?limit=100`), [base, keyName])
  const e = ex.data
  return (
    <Modal wide title={<>来源与修改历史 · <span className="font-mono">{keyName}</span></>} onClose={onClose}>
      <SectionTitle>客户端现在拿到的值</SectionTitle>
      {!e ? <Skeleton className="h-16 rounded-lg" /> : (
        <div className="mb-6 rounded-lg border bg-muted/30 p-4 text-sm">
          <div className="font-medium">{e.summary}</div>
          {e.found && <div className="mt-2 whitespace-pre-wrap break-all font-mono text-[13px]">{e.secret && <Icon name="lock" size={12} className="mr-1 inline text-muted-foreground" />}{e.value || <EmptyStr />}</div>}
          {e.notes.length > 0 && <ul className="mb-0 mt-3 list-disc space-y-1 pl-5 text-muted-foreground">{e.notes.map((n, i) => <li key={i}>{n}</li>)}</ul>}
        </div>
      )}
      <SectionTitle>修改历史 <span className="font-normal text-muted-foreground">· 只统计发布过的版本，草稿里的修改不算</span></SectionTitle>
      {!hist.data ? <Skeleton className="h-16 rounded-lg" /> : !hist.data.length ? <div className="py-3 text-sm text-muted-foreground">还没有发布过这个 key</div> : (
        <ol className="m-0 list-none space-y-2 p-0">
          {hist.data.map(c => (
            <li key={c.releaseId} className="rounded-lg border px-3.5 py-2.5">
              <div className="flex flex-wrap items-center gap-2 text-sm">
                <span className="font-mono font-semibold">v{c.version}</span>
                <Tag tone={kindName[c.kind][1]}>{kindName[c.kind][0]}</Tag>
                <Tag tone={changeType[c.type][1]}>{changeType[c.type][0]}</Tag>
                <span className="min-w-0 truncate">{c.title || <span className="text-muted-foreground">未填写标题</span>}</span>
                <span className="ml-auto text-xs text-muted-foreground">{c.by} · {fmtTime(c.at)}{c.approvedBy && <> · {c.approvedBy} 批准</>}</span>
              </div>
              <div className="mt-1.5 whitespace-pre-wrap break-all font-mono text-[12.5px]">
                {c.type !== 'added' && <del className="text-red-600/80 dark:text-red-400/80">{c.old || '（空字符串）'}</del>}
                {c.type === 'modified' && '\n'}
                {c.type !== 'deleted' && <ins className="text-emerald-700 no-underline dark:text-emerald-400">{c.new || '（空字符串）'}</ins>}
              </div>
            </li>
          ))}
        </ol>
      )}
    </Modal>
  )
}

function ItemModal({ base, item, override, prompt, onClose, onSaved }: { base: string; item: Item | null; override?: boolean; prompt?: boolean; onClose: () => void; onSaved: () => void }) {
  const [key, setKey] = useState(item?.key || '')
  const [value, setValue] = useState(item && !item.secret ? item.value : '')
  const [comment, setComment] = useState(item?.comment || '')
  const [secret, setSecret] = useState(item?.secret || false)
  const [expires, setExpires] = useState(item?.expiry?.expiresAt ? item.expiry.expiresAt.slice(0, 10) : '')
  const [remind, setRemind] = useState(String(item?.expiry?.remindDays || 14))
  const [err, setErr] = useState('')
  const { busy, run } = useAction()
  const keepSecret = !override && !!item?.secret && secret && value === ''
  const save = async () => {
    setErr('')
    try {
      await run(async () => {
        await put(`${base}/items/${enc(key)}`, { value: keepSecret ? null : value, comment, secret })
        const before = item?.expiry?.expiresAt ? item.expiry.expiresAt.slice(0, 10) : ''
        if (secret && !override && (expires !== before || (expires && String(item?.expiry?.remindDays) !== remind))) {
          await put(`${base}/items/${enc(key)}/expiry`, { expiresAt: expires, remindDays: Number(remind) || 14 })
        }
      }, item ? '已保存到草稿' : '已添加到草稿')
      onSaved(); onClose()
    } catch (e) { if (e instanceof ApiError) setErr(e.message) }
  }
  return (
    <Modal wide={prompt} title={override ? '覆盖公共配置' : item ? (prompt ? '编辑 Prompt 模板' : '编辑配置') : (prompt ? '新增 Prompt 模板' : '新增配置')} description="修改先保存在草稿里，点击「发布」后才会推送给客户端。" onClose={onClose}
      footer={<><Button variant="outline" onClick={onClose}>取消</Button><Button disabled={busy || !key} onClick={save}>保存到草稿</Button></>}>
      <Field label="Key"><Input className="font-mono" autoFocus={!item} disabled={!!item} value={key} onChange={e => setKey(e.target.value.trim())} placeholder={prompt ? 'order.summary' : 'spring.datasource.url'} /></Field>
      <Field label={prompt ? '模板' : 'Value'} hint={prompt ? <>可以用 {'{{变量}}'}、{'{{对象.字段}}'}。{promptVars(value).length > 0 ? '用到的变量：' + promptVars(value).join('、') : ''}</> : undefined}>
        <Textarea className={cn('font-mono text-[13px]', prompt ? 'min-h-[300px] leading-relaxed' : 'min-h-[90px]')} autoFocus={!!item} value={value} onChange={e => setValue(e.target.value)} placeholder={item?.secret && !override ? '留空则保持原值不变' : ''} />
      </Field>
      <Field label="备注"><Input value={comment} onChange={e => setComment(e.target.value)} placeholder="这个配置的用途，方便同事理解" /></Field>
      <label className="flex cursor-pointer items-start gap-2.5 rounded-lg border p-3 text-sm transition-colors hover:bg-muted/40">
        <Checkbox className="mt-0.5" checked={secret} onCheckedChange={v => setSecret(v === true)} />
        <span><span className="font-medium">敏感配置</span> <span className="text-muted-foreground">· 加密存储，控制台默认隐藏，只下发给带 token 的客户端</span></span>
      </label>
      {secret && !override && (
        <div className="mt-4 grid grid-cols-[1fr_auto] gap-3">
          <Field className="mb-0" label="到期时间" hint="比如模型 API Key 的有效期。快到期和到期时在概览页和 Webhook 提醒；留空表示不过期。">
            <Input type="date" value={expires} onChange={e => setExpires(e.target.value)} />
          </Field>
          <Field className="mb-0 w-28" label="提前提醒"><div className="flex items-center gap-1.5"><Input type="number" min={1} max={365} disabled={!expires} value={remind} onChange={e => setRemind(e.target.value)} /><span className="text-sm text-muted-foreground">天</span></div></Field>
        </div>
      )}
      {item?.expiry?.rotatedAt && <p className="mb-0 mt-3 text-xs text-muted-foreground">最近轮换：{item.expiry.rotatedBy} · {fmtTime(item.expiry.rotatedAt)}（每次写入新的值都算一次轮换）</p>}
      {err && <Banner tone="red" className="mb-0 mt-4">{err}</Banner>}
    </Modal>
  )
}

function PropsText({ base, s, onDone, onCancel }: { base: string; s: State; onDone: () => void; onCancel: () => void }) {
  const initial = useMemo(() => s.items.map(i => (i.comment ? `# ${i.comment}\n` : '') + `${i.key} = ${i.secret ? '••••••' : i.value.replace(/\n/g, '\\n')}`).join('\n') + '\n', [s.items])
  const [text, setText] = useState(initial)
  const { busy, run } = useAction()
  const [issues, setIssues] = useState<Issue[]>([])
  return (
    <div className="p-5">
      <Banner tone="blue">按 properties 语法编辑全部配置。保存时会和草稿对比：删掉的行会删除，敏感配置保留 •••••• 即不改动。</Banner>
      <Textarea className="min-h-[360px] font-mono text-[13px] leading-relaxed" value={text} onChange={e => setText(e.target.value)} spellCheck={false} />
      {issues.length > 0 && <div className="mt-4"><Issues issues={issues} /></div>}
      <div className="mt-4 flex justify-end gap-2">
        <Button variant="outline" onClick={onCancel}>取消</Button>
        <Button disabled={busy} onClick={() => run(() => put(base + '/text', { text }), '已保存到草稿').then(onDone).catch(e => e instanceof ApiError && setIssues(e.issues.length ? e.issues : [{ path: '', message: e.message }]))}>保存到草稿</Button>
      </div>
    </div>
  )
}

const docPlaceholder: Record<string, string> = {
  json: '{\n  "key": "value"\n}',
  yaml: 'key: value',
  'model-route': '{\n  "model": "your-model",\n  "temperature": 0.3,\n  "maxTokens": 2048,\n  "timeoutMs": 30000,\n  "fallbackModels": ["your-small-model"],\n  "tools": ["search"]\n}',
}

/** The {{variables}} a prompt template uses, in order of first use (same rule as the server). */
export function promptVars(t: string): string[] {
  const out: string[] = []
  for (const m of t.matchAll(/\{\{\s*([A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*)\s*\}\}/g)) if (!out.includes(m[1])) out.push(m[1])
  return out
}

// ---------- json / yaml / text / model-route ----------
function DocEditor({ s, base, canEdit, onSaved }: { s: State; base: string; canEdit: boolean; onSaved: () => void }) {
  const current = s.items.find(i => i.key === 'content')?.value ?? ''
  const [text, setText] = useState(current)
  const [issues, setIssues] = useState<Issue[]>([])
  const [checked, setChecked] = useState<string | null>(null)
  const [history, setHistory] = useState(false)
  const { busy, run } = useAction()
  useEffect(() => setText(current), [current])
  const dirty = text !== current
  const check = async (t: string) => {
    const r = await post<{ issues: Issue[] }>('/api/schema/check', { format: s.namespace.format, schema: s.namespace.schema, content: t }).catch(() => ({ issues: [] }))
    setIssues(r.issues)
    setChecked(t)
  }
  useEffect(() => { const h = setTimeout(() => check(text), 400); return () => clearTimeout(h) }, [text]) // eslint-disable-line
  return (
    <div className="p-5">
      <Textarea className={cn('min-h-[380px] font-mono text-[13px] leading-relaxed', !canEdit && 'bg-muted/30')} value={text} readOnly={!canEdit} onChange={e => setText(e.target.value)} spellCheck={false}
        placeholder={docPlaceholder[s.namespace.format] || ''} />
      <div className="mt-3 flex flex-wrap items-center gap-3">
        {checked !== text
          ? <span className="text-sm text-muted-foreground">正在检查…</span>
          : issues.length
          ? <span className="inline-flex items-center gap-1.5 text-sm font-medium text-red-600 dark:text-red-400"><Icon name="alert" size={15} />{issues.length} 个问题</span>
          : <span className="inline-flex items-center gap-1.5 text-sm text-emerald-600 dark:text-emerald-400"><Icon name="check" size={15} />{s.namespace.format === 'text' ? '文本' : s.namespace.format === 'model-route' ? '语法和模型路由 Schema ' : '语法' + (s.namespace.schema ? '和 Schema ' : '')}检查通过</span>}
        <div className="ml-auto flex gap-2">
          <Button variant="ghost" onClick={() => setHistory(true)}><Icon name="history" />来源与修改历史</Button>
          {canEdit && dirty && <Button variant="outline" onClick={() => setText(current)}>撤销编辑</Button>}
          {canEdit && <Button disabled={!dirty || busy} onClick={() => run(() => put(`${base}/items/content`, { value: text }), '已保存到草稿').then(onSaved)}>保存到草稿</Button>}
        </div>
      </div>
      {history && <KeyHistoryModal base={base} keyName="content" onClose={() => setHistory(false)} />}
      {checked === text && issues.length > 0 && <div className="mt-3"><Issues issues={issues} /></div>}
      {s.link && (
        <details className="group mt-5 rounded-lg border" open={!current}>
          <summary className="flex cursor-pointer select-none items-center gap-2 px-4 py-3 text-sm text-muted-foreground transition-colors hover:text-foreground [&::-webkit-details-marker]:hidden">
            <Icon name="copy" size={14} />公共配置（来自 {s.link.app}{s.link.head ? ` v${s.link.head.version}` : ''}）
          </summary>
          <div className="border-t px-4 pb-4 pt-3">
            <p className="mb-3 mt-0 text-xs leading-relaxed text-muted-foreground">{s.namespace.format === 'text' ? '这里写了内容就整篇替换公共内容，留空则直接使用公共内容。' : '这里只写要覆盖的字段。发布后和公共配置深度合并：对象逐层合并，数组和普通值整体替换。'}</p>
            <CodeBlock className="max-h-[280px]">{s.link.items.find(i => i.key === 'content')?.value || ' '}</CodeBlock>
          </div>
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
    <Banner tone={gate.kind === 'freeze' ? 'red' : 'amber'} className="items-start">
      <div>{gateText(gate)}</div>
      {gate.canOverride && <>
        <label className="mt-3 flex cursor-pointer items-center gap-2 text-sm font-medium"><Checkbox checked={!!value.emergency} onCheckedChange={v => onChange({ ...value, emergency: v === true })} />紧急发布</label>
        {value.emergency && <Input className="mt-2.5 text-foreground" placeholder="紧急发布原因（必填，会写进发布说明和审计日志）" value={value.emergencyReason || ''} onChange={e => onChange({ ...value, emergencyReason: e.target.value })} />}
      </>}
    </Banner>
  )
}
const gateBlocks = (g: Gate | null | undefined, o: Override) => !!g && !g.open && !(o.emergency && o.emergencyReason?.trim())

export function GrayStrategy({ value, onChange, version }: { value: string; onChange: (v: string) => void; version: number }) {
  const opt = (v: string, title: string, desc: string) => (
    <label className={cn('flex cursor-pointer items-start gap-2.5 rounded-lg border p-3 text-sm transition-colors hover:bg-muted/40', value === v && 'border-foreground/30 bg-muted/50')}>
      <RadioGroupItem value={v} className="mt-0.5" />
      <span><span className="font-medium">{title}</span> <span className="text-muted-foreground">· {desc}</span></span>
    </label>
  )
  return (
    <FieldGroup label={`当前有进行中的灰度 v${version}，全量发布后灰度怎么处理？`}>
      <RadioGroup value={value} onValueChange={onChange} className="gap-2">
        {opt('end', '结束灰度', '所有实例都拿到这次发布的内容，灰度版本保留在历史里')}
        {opt('keep', '保留灰度', '灰度实例继续用灰度版本，其他实例拿到这次发布的内容')}
      </RadioGroup>
    </FieldGroup>
  )
}

function ScheduleBanner({ s, onChanged }: { s: State; onChanged: () => void }) {
  const sc = s.schedule!
  const [cancel, setCancel] = useState(false)
  const { run } = useAction()
  return (
    <>
      <Banner tone="blue" actions={sc.canCancel && <Button size="sm" variant="outline" onClick={() => setCancel(true)}>取消定时发布</Button>}>
        定时发布「{sc.title || '未命名'}」将在 <b className="font-semibold">{fmtTime(sc.runAt)}</b> 执行，由 {sc.createdBy} 创建。之后再改草稿不会影响这次发布的内容。
      </Banner>
      {cancel && <Confirm title="取消这次定时发布？" body="草稿保持不变，你可以稍后重新发布。" okText="取消定时发布" danger
        onOk={() => run(() => post(`/api/schedules/${sc.id}/cancel`), '定时发布已取消').then(onChanged)} onClose={() => setCancel(false)} />}
    </>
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
      <span className="mr-auto self-center truncate font-mono text-xs text-muted-foreground">{s.scope.env} / {s.scope.cluster} / {s.scope.namespace}</span>
      <Button variant="outline" onClick={onClose}>取消</Button>
      <Button disabled={busy || issues.length > 0 || blocked} onClick={submit}><Icon name="rocket" />{approval ? '提交申请' : later ? '定时发布' : gray ? '灰度发布' : ov.emergency ? '紧急发布' : '发布'}</Button>
    </>}>
      {s.envProtected && <Banner tone="amber">这是受保护环境 <b className="font-semibold">{s.scope.env}</b>，发布前请再确认一次改动。</Banner>}
      {approval && <Banner tone="indigo">这个命名空间的发布需要另一位负责人审批，提交后改动会锁定在申请里。</Banner>}
      <div className="grid gap-x-4 sm:grid-cols-2">
        <Field label="发布标题"><Input autoFocus placeholder={`例如：调大连接池（${s.changes.length} 处改动）`} value={title} onChange={e => setTitle(e.target.value)} /></Field>
        <Field label="说明"><Input placeholder="可选" value={comment} onChange={e => setComment(e.target.value)} /></Field>
      </div>
      <FieldGroup label="发布时间" hint={later ? `按你电脑的时区计算。到点时发布的是现在这份改动${approval ? '（批准后才会排期）' : ''}；如果到点前有人发布过，这次定时发布会自动作废，不会覆盖别人的改动。` : s.schedule && !approval ? '已有一个定时发布在排队，取消后才能再定时。' : '确认后立即推送给客户端。'}>
        <div className="flex flex-wrap items-center gap-3">
          <Tabs value={when} onValueChange={v => setWhen(v as 'now' | 'later')}>
            <TabsList>
              <TabsTrigger value="now">立即</TabsTrigger>
              <TabsTrigger value="later" disabled={!!s.schedule && !approval}>定时</TabsTrigger>
            </TabsList>
          </Tabs>
          {later && <Input type="datetime-local" className="w-auto" value={at} onChange={e => setAt(e.target.value)} />}
        </div>
      </FieldGroup>
      {!later && <EmergencyFields gate={gate} value={ov} onChange={setOv} />}
      {later && gate && !gate.open && <div className="mb-4 text-xs text-muted-foreground">{gateText(gate)} 定时发布会检查到点那一刻是否允许发布。</div>}
      {s.gray && !gray && <GrayStrategy value={strategy} onChange={setStrategy} version={s.gray.version} />}
      <FieldGroup label={`本次改动（${s.changes.length}）`}><DiffView changes={s.changes} /></FieldGroup>
      <Issues issues={issues} />
      {err && <Banner tone="red">{err}</Banner>}
      <div className={cn('mt-2 rounded-lg border p-4 transition-colors', gray && 'border-amber-300 bg-amber-50/40 dark:border-amber-900/60 dark:bg-amber-950/20')}>
        <label className={cn('flex items-center gap-2 text-sm', s.gray ? 'cursor-not-allowed' : 'cursor-pointer')}>
          <Checkbox checked={gray} onCheckedChange={v => setGray(v === true)} disabled={!!s.gray} />
          <span className="font-medium">灰度发布</span><span className="text-muted-foreground">· 先让一部分实例拿到新配置，观察没问题再全量</span>
        </label>
        {s.gray && <div className="mt-1.5 pl-6 text-xs text-muted-foreground">当前已有灰度在进行，需要先全量或撤销。</div>}
        {gray && <div className="mt-4"><GrayRulesEditor rules={rules} onChange={setRules} /></div>}
      </div>
    </Modal>
  )
}

function Chips({ items, onRemove }: { items: string[]; onRemove?: (x: string) => void }) {
  if (!items.length) return null
  return (
    <div className="flex flex-wrap gap-1.5">
      {items.map(x => (
        <span key={x} className={cn('inline-flex items-center gap-1 rounded-md border bg-muted/60 py-0.5 font-mono text-xs', onRemove ? 'pl-2 pr-0.5' : 'px-2')}>
          {x}
          {onRemove && <button type="button" aria-label="移除" className="grid size-4 place-items-center rounded text-muted-foreground hover:bg-background hover:text-foreground" onClick={() => onRemove(x)}><Icon name="x" size={11} /></button>}
        </span>
      ))}
    </div>
  )
}

function GrayRulesEditor({ rules, onChange }: { rules: GrayRules; onChange: (r: GrayRules) => void }) {
  const [ip, setIp] = useState('')
  const [label, setLabel] = useState('')
  const add = (k: 'ips' | 'labels', v: string, clear: () => void) => { v = v.trim(); if (v && !rules[k].includes(v)) onChange({ ...rules, [k]: [...rules[k], v] }); clear() }
  return (
    <div className="grid gap-5 md:grid-cols-3">
      <FieldGroup className="mb-0" label={<>按比例 <span className="ml-1 font-semibold tabular-nums text-foreground">{rules.percent}%</span></>} hint="按实例 ID 稳定分桶，同一实例不会来回切换">
        <input type="range" className="my-2.5 h-1.5 w-full cursor-pointer accent-foreground" min={0} max={100} step={1} value={rules.percent} onChange={e => onChange({ ...rules, percent: +e.target.value })} />
      </FieldGroup>
      <FieldGroup className="mb-0" label="指定 IP / 网段">
        <Input className="font-mono text-[13px]" placeholder="10.0.1.12 或 10.0.0.0/16，回车添加" value={ip} onChange={e => setIp(e.target.value)} onKeyDown={e => { if (e.key === 'Enter') { e.preventDefault(); add('ips', ip, () => setIp('')) } }} />
        <Chips items={rules.ips} onRemove={x => onChange({ ...rules, ips: rules.ips.filter(y => y !== x) })} />
      </FieldGroup>
      <FieldGroup className="mb-0" label="实例标签">
        <Input className="font-mono text-[13px]" placeholder="canary，回车添加" value={label} onChange={e => setLabel(e.target.value)} onKeyDown={e => { if (e.key === 'Enter') { e.preventDefault(); add('labels', label, () => setLabel('')) } }} />
        <Chips items={rules.labels} onRemove={x => onChange({ ...rules, labels: rules.labels.filter(y => y !== x) })} />
      </FieldGroup>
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
  const [tagging, setTagging] = useState<Release | null>(null)
  const [untag, setUntag] = useState<ReleaseTag | null>(null)
  const { run } = useAction()
  if (!list.data) return <div className="space-y-3 p-5">{[0, 1, 2].map(i => <Skeleton key={i} className="h-12 rounded-lg" />)}</div>
  if (!list.data.length) return <Empty icon="history" title="还没有发布记录" />
  const toggle = (id: number) => setCmp(c => c.includes(id) ? c.filter(x => x !== id) : [...c.slice(-1), id])
  return (
    <div className="p-5">
      <div className="mb-5 flex flex-wrap items-center gap-3">
        <span className="text-sm text-muted-foreground">勾选两个版本可以对比；回滚会生成一个新版本，历史不会被改写。</span>
        <Button size="sm" variant="outline" className="ml-auto" disabled={cmp.length !== 2} onClick={() => setCmpOpen(true)}><Icon name="compare" size={13} />对比所选版本</Button>
      </div>
      {!!s.tags?.length && (
        <div className="mb-5 rounded-lg border p-3.5">
          <div className="mb-2 text-sm font-medium">版本标签 <span className="font-normal text-muted-foreground">· 配置了标签的客户端读标签指向的版本，不受灰度影响；把标签挪回旧版本就是回滚</span></div>
          <div className="flex flex-wrap gap-2">
            {s.tags.map(t => (
              <span key={t.name} className="inline-flex items-center gap-2 rounded-md border bg-muted/30 py-1 pl-2.5 pr-1 text-sm">
                <Icon name="tag" size={13} className="text-indigo-500" /><span className="font-mono font-medium">{t.name}</span>
                <span className="text-muted-foreground">→ v{t.version}</span>
                <span className="text-xs text-muted-foreground">{t.updatedBy} · {timeAgo(t.updatedAt)}</span>
                {canEdit && <Button variant="ghost" size="icon-sm" className="hover:text-destructive" title="删除标签" aria-label={`删除标签 ${t.name}`} onClick={() => setUntag(t)}><Icon name="x" size={13} /></Button>}
              </span>
            ))}
          </div>
        </div>
      )}
      <ol className="relative">
        {list.data.map((r, idx) => {
          const last = idx === list.data!.length - 1
          const picked = cmp.includes(r.id)
          return (
            <li key={r.id} className="relative pb-1 pl-8 last:pb-0">
              {!last && <span className="absolute bottom-0 left-[7px] top-6 w-px bg-border" aria-hidden />}
              <span aria-hidden className={cn('absolute left-0 top-[13px] size-[15px] rounded-full border-2 bg-background',
                r.head ? 'border-emerald-500 bg-emerald-500 ring-4 ring-emerald-500/15 dark:ring-emerald-400/15'
                  : r.kind === 'gray' ? 'border-amber-500 dark:border-amber-400'
                    : r.kind === 'rollback' ? 'border-red-400 dark:border-red-500' : 'border-muted-foreground/40')} />
              <div className={cn('rounded-lg px-3 py-2.5 transition-colors hover:bg-muted/40', picked && 'bg-muted/60 hover:bg-muted/60')}>
                <div className="flex flex-wrap items-center gap-2.5">
                  <Checkbox aria-label={`选择 v${r.version}`} checked={picked} onCheckedChange={() => toggle(r.id)} />
                  <span className="font-mono text-sm font-semibold">v{r.version}</span>
                  <Tag tone={kindName[r.kind][1]}>{kindName[r.kind][0]}</Tag>
                  {r.head && <Tag tone="green"><span className="size-1.5 rounded-full bg-emerald-500" />线上</Tag>}
                  {(s.tags || []).filter(t => t.releaseId === r.id).map(t => <Tag key={t.name} tone="indigo" className="font-mono" title={`标签 ${t.name}：${t.updatedBy} 于 ${fmtTime(t.updatedAt)} 设置${t.comment ? '，' + t.comment : ''}`}><Icon name="tag" size={11} />{t.name}</Tag>)}
                  <span className="min-w-0 truncate text-sm font-medium">{r.title || <span className="font-normal text-muted-foreground">未填写标题</span>}</span>
                  <span className="ml-auto flex items-center gap-1.5">
                    <Button variant="ghost" size="sm" className="h-7 px-2" onClick={() => setOpen(r)}>详情</Button>
                    {canEdit && <Button variant="ghost" size="sm" className="h-7 px-2" onClick={() => setTagging(r)}><Icon name="tag" size={13} />打标签</Button>}
                    {canEdit && !r.head && r.kind !== 'gray' && <Button variant="outline" size="sm" className="h-7 px-2.5" onClick={() => setRollback(r)}><Icon name="undo" size={13} />回滚到此版本</Button>}
                  </span>
                </div>
                <div className="mt-1 pl-[26px] text-xs text-muted-foreground">
                  {r.createdBy} · {fmtTime(r.createdAt)} · {r.keys} 项 · <span className="font-mono">{r.checksum}</span>{r.comment && <> · {r.comment}</>}
                </div>
              </div>
            </li>
          )
        })}
      </ol>
      {open && <ReleaseModal base={base} r={open} onClose={() => setOpen(null)} />}
      {cmpOpen && <CompareModal base={base} ids={[...cmp].sort((a, b) => a - b)} all={list.data} onClose={() => setCmpOpen(false)} />}
      {rollback && <RollbackModal base={base} r={rollback} s={s} onClose={() => setRollback(null)} onDone={() => { onRolledBack(); list.reload() }} />}
      {tagging && <TagModal base={base} r={tagging} s={s} onClose={() => setTagging(null)} onDone={onRolledBack} />}
      {untag && <Confirm title={`删除标签 ${untag.name}？`} danger okText="删除标签"
        body={`配置了 ${untag.name} 标签的客户端会改读线上版本（有灰度时按灰度规则）。`}
        onOk={() => run(() => del(`${base}/tags/${enc(untag.name)}`), '标签已删除').then(onRolledBack)} onClose={() => setUntag(null)} />}
    </div>
  )
}

/** Moves (or creates) a release tag onto release r. */
function TagModal({ base, r, s, onClose, onDone }: { base: string; r: Release; s: State; onClose: () => void; onDone: () => void }) {
  const existing = s.tags || []
  const [name, setName] = useState(existing.find(t => t.releaseId !== r.id)?.name || 'stable')
  const [comment, setComment] = useState('')
  const [ov, setOv] = useState<Override>({})
  const [gate, setGate] = useState(s.gate)
  const [err, setErr] = useState('')
  const { busy, run } = useAction()
  const cur = existing.find(t => t.name === name)
  const valid = /^[a-z][a-z0-9_-]{0,31}$/.test(name)
  const save = () => {
    setErr('')
    run(() => put(`${base}/tags/${enc(name)}`, { releaseId: r.id, comment, ...ov }), `标签 ${name} 已指向 v${r.version}`)
      .then(() => { onDone(); onClose() })
      .catch(e => { if (e instanceof ApiError) { if (e.gate) setGate(e.gate); else setErr(e.message) } })
  }
  return (
    <Modal title={`给 v${r.version} 打标签`} description="SDK 配置了这个标签的实例会立即改读这个版本。" onClose={onClose}
      footer={<><Button variant="outline" onClick={onClose}>取消</Button><Button disabled={busy || !valid || cur?.releaseId === r.id || gateBlocks(gate, ov)} onClick={save}>{cur ? '移动标签' : '创建标签'}</Button></>}>
      <Field label="标签" hint={cur ? (cur.releaseId === r.id ? `${name} 已经指向 v${r.version}` : `${name} 现在指向 v${cur.version}，保存后改为 v${r.version}`) : '小写字母、数字、_ 和 -，以字母开头，比如 stable、canary'}>
        <Input className="font-mono" autoFocus value={name} onChange={e => setName(e.target.value.trim())} list="dbollo-tags" />
        <datalist id="dbollo-tags">{['stable', 'canary', ...existing.map(t => t.name)].filter((x, i, a) => a.indexOf(x) === i).map(x => <option key={x} value={x} />)}</datalist>
      </Field>
      <Field label="说明"><Input value={comment} onChange={e => setComment(e.target.value)} placeholder="可选，比如：线上验证通过" /></Field>
      <EmergencyFields gate={gate} value={ov} onChange={setOv} />
      {err && <Banner tone="red" className="mb-0 mt-4">{err}</Banner>}
    </Modal>
  )
}

function SectionTitle({ children, className }: { children: ReactNode; className?: string }) {
  return <h3 className={cn('mb-2.5 text-sm font-semibold', className)}>{children}</h3>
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
      <KV className="mb-6 rounded-lg border bg-muted/30 p-4" items={[
        ['类型', <Tag tone={kindName[r.kind][1]}>{kindName[r.kind][0]}</Tag>],
        ['发布人', <>{r.createdBy} · {fmtTime(r.createdAt)}</>],
        ['校验和', <span className="font-mono">{r.checksum}</span>],
        !!r.comment && ['说明', r.comment],
      ]} />
      <SectionTitle>相对上一版本的改动</SectionTitle>
      {diff.data ? <DiffView changes={diff.data} /> : <Skeleton className="h-16 rounded-lg" />}
      <div className="mb-2.5 mt-6 flex items-center">
        <SectionTitle className="mb-0">完整内容</SectionTitle>
        <Button variant="ghost" size="sm" className="ml-auto h-7 px-2" onClick={() => full.data?.text && copy(full.data.text, toast)}><Icon name="copy" size={13} />复制</Button>
      </div>
      <CodeBlock className="max-h-[320px]">{full.data?.text || ' '}</CodeBlock>
    </Modal>
  )
}

function CompareModal({ base, ids, all, onClose }: { base: string; ids: number[]; all: Release[]; onClose: () => void }) {
  const d = useLoad(() => get<Change[]>(`${base}/diff?from=${ids[0]}&to=${ids[1]}`), [ids.join()])
  const v = (id: number) => 'v' + all.find(r => r.id === id)?.version
  return <Modal wide title={`${v(ids[0])} → ${v(ids[1])}`} onClose={onClose}>{d.data ? <DiffView changes={d.data} emptyText="两个版本内容相同" /> : <Skeleton className="h-16 rounded-lg" />}</Modal>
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
    <Modal wide title={`回滚到 v${r.version}`} description={`会生成一个内容与 v${r.version} 相同的新版本并立即推送给所有实例。线上会发生这些变化：`} onClose={onClose} footer={<><Button variant="outline" onClick={onClose}>取消</Button>
      <Button variant="destructive" disabled={busy || blocked} onClick={() => run(() => post(base + '/rollback', { releaseId: r.id, restoreDraft: restore, comment, grayStrategy: s.gray ? strategy : undefined, ...ov }), `已回滚到 v${r.version}，客户端正在更新`).then(() => { onDone(); onClose() }).catch(e => e instanceof ApiError && e.gate && setGate(e.gate))}><Icon name="undo" />确认回滚</Button></>}>
      {d.data ? <DiffView changes={d.data} /> : <Skeleton className="h-16 rounded-lg" />}
      <Field className="mt-5" label="回滚原因"><Input value={comment} onChange={e => setComment(e.target.value)} placeholder="例如：v12 导致超时" /></Field>
      <label className="mb-4 flex cursor-pointer items-center gap-2 text-sm"><Checkbox checked={restore} onCheckedChange={v => setRestore(v === true)} />同时把草稿恢复为 v{r.version}（否则未发布的修改会保留）</label>
      {s.gray && <GrayStrategy value={strategy} onChange={setStrategy} version={s.gray.version} />}
      <EmergencyFields gate={gate} value={ov} onChange={setOv} />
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
  // the automatic rollout changes the rules in the background
  useEffect(() => { if (g) setRules({ ...g.rules, ips: g.rules.ips || [], labels: g.rules.labels || [] }) }, [g?.id, g?.updatedAt, g?.rules.percent]) // eslint-disable-line
  if (!g || !rules) return (
    <div className="p-5">
      <Empty icon="gray" title="当前没有进行中的灰度" className="py-8">发布时勾选「灰度发布」，可以按比例、IP 网段或实例标签让一部分实例先拿到新配置。启用指标门禁后，灰度期间会按指标自动判断好坏，还可以自动分步放量。</Empty>
      <GateSection s={s} base={base} onChanged={onChanged} />
    </div>
  )
  const pct = s.instances > 0 ? Math.min(100, (g.instances / s.instances) * 100) : 0
  return (
    <div className="p-5">
      <div className="mb-5 flex flex-wrap items-end gap-x-10 gap-y-4">
        <div>
          <div className="text-xs text-muted-foreground">灰度版本</div>
          <div className="mt-1 font-mono text-2xl font-semibold tracking-tight">v{g.version}</div>
        </div>
        <div>
          <div className="text-xs text-muted-foreground">已命中实例</div>
          <div className="mt-1 text-2xl font-semibold tabular-nums tracking-tight">{g.instances}<span className="text-sm font-normal text-muted-foreground"> / {s.instances}</span></div>
        </div>
        <div>
          <div className="text-xs text-muted-foreground">开始于</div>
          <div className="mt-1 text-sm">{g.createdBy} · {timeAgo(g.createdAt)}</div>
        </div>
        {canEdit && <div className="ml-auto flex gap-2">
          <Button variant="destructive-outline" onClick={() => setConfirm('abort')}>撤销灰度</Button>
          <Button onClick={() => setConfirm('promote')}><Icon name="rocket" />全量发布</Button>
        </div>}
      </div>
      {s.instances > 0 && (
        <div className="mb-6 h-2 w-full overflow-hidden rounded-full bg-muted" role="progressbar" aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(pct)}>
          <div className="h-full rounded-full bg-amber-500 transition-[width] duration-500 dark:bg-amber-400" style={{ width: `${pct}%` }} />
        </div>
      )}
      <div className="rounded-lg border p-4">
        <SectionTitle className="mb-1">灰度规则</SectionTitle>
        <div className="mb-4 text-sm text-muted-foreground">满足任意一条规则的实例拿到灰度配置。修改规则会立即推送，不需要重新发布。</div>
        <GrayRulesEditor rules={rules} onChange={canEdit ? setRules : () => {}} />
        {canEdit && gate && !gate.open && <div className="mt-4"><EmergencyFields gate={gate} value={ov} onChange={setOv} /></div>}
        {canEdit && <div className="mt-4 flex justify-end"><Button variant="outline" disabled={busy || gateBlocks(gate, ov)} onClick={() => run(() => put(base + '/gray', { ...rules, ...ov }), '灰度规则已更新').then(onChanged).catch(onGate)}>保存规则</Button></div>}
      </div>
      <SectionTitle className="mt-6">灰度内容（相对线上版本）</SectionTitle>
      {diff.data ? <DiffView changes={diff.data} /> : <Skeleton className="h-16 rounded-lg" />}
      <GateSection s={s} base={base} onChanged={onChanged} />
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
  if (!q.data) return <div className="space-y-2 p-5">{[0, 1, 2].map(i => <Skeleton key={i} className="h-9 rounded-md" />)}</div>
  if (!q.data.length) return <Empty icon="server" title="暂无在线实例">客户端拉取或订阅这个命名空间后会出现在这里（5 分钟内有活动即视为在线）。</Empty>
  return (
    <Table>
      <TableHeader>
        <TableRow className="hover:bg-transparent">
          <TableHead className="pl-5">实例</TableHead><TableHead>IP</TableHead><TableHead>标签</TableHead><TableHead>当前版本</TableHead><TableHead>连接</TableHead><TableHead className="pr-5">最近活动</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>{q.data.map(i => (
        <TableRow key={i.id + i.ip}>
          <TableCell className="pl-5 font-mono text-[13px]">{i.id || '—'}</TableCell>
          <TableCell className="font-mono text-[13px]">{i.ip}</TableCell>
          <TableCell><Chips items={i.labels || []} /></TableCell>
          <TableCell><span className="inline-flex items-center gap-1.5"><span className="font-mono text-[13px]">v{i.version}</span>{i.gray && <Tag tone="amber">灰度</Tag>}</span></TableCell>
          <TableCell><div className="flex flex-wrap gap-1.5">{i.watching ? <Tag tone="green"><span className="size-1.5 animate-pulse rounded-full bg-emerald-500" />实时推送</Tag> : <Tag>轮询</Tag>}{i.anonymous && <Tag tone="amber" title="最近一次请求没有带本应用的有效 client 令牌"><Icon name="unlock" size={11} />未带令牌</Tag>}</div></TableCell>
          <TableCell className="pr-5 text-xs text-muted-foreground">{timeAgo(i.lastSeen)}</TableCell>
        </TableRow>))}</TableBody>
    </Table>
  )
}

// ---------- settings ----------
function schemaHint(format: string) {
  if (format === 'prompt') return '用 JSON Schema 的 properties 列出模板可以用的变量，每个字段是一个变量。模板里用到未声明的变量不能发布；变量名只能包含字母、数字和 _。关联的公共命名空间两边声明的变量都可以用。'
  if (format === 'model-route') return '发布前总会先按内置的模型路由 Schema 检查（model 必填，temperature 0–2，maxTokens、timeoutMs 为正整数，降级模型不能和 model 相同）。这里可以再加自己的约束，比如限定可用的模型。'
  return <>{format === 'properties' ? 'properties 的值会先按数字、布尔值自动转换再校验。' : '发布前校验整篇文档。'}不满足 Schema 的配置无法发布。</>
}

function Settings({ s, onChanged }: { s: State; onChanged: () => void }) {
  const n = s.namespace
  const [f, setF] = useState({ description: n.description, schema: n.schema, requireApproval: n.requireApproval, public: !!n.public })
  const [deleting, setDeleting] = useState(false)
  const [err, setErr] = useState('')
  const { busy, run } = useAction()
  const isOwner = s.role === 'owner'
  const sample = n.format === 'prompt'
    ? '{\n  "type": "object",\n  "properties": {\n    "userName": { "type": "string", "description": "用户称呼" },\n    "order": { "type": "object", "description": "订单，模板里用 {{order.id}}" }\n  }\n}'
    : n.format === 'model-route'
    ? '{\n  "properties": {\n    "model": { "enum": ["model-a", "model-b"] },\n    "maxTokens": { "maximum": 4096 }\n  }\n}'
    : n.format === 'properties'
    ? '{\n  "type": "object",\n  "required": ["server.port"],\n  "properties": {\n    "server.port": { "type": "integer", "minimum": 1, "maximum": 65535 },\n    "feature.enabled": { "type": "boolean" }\n  }\n}'
    : '{\n  "type": "object",\n  "required": ["timeoutMs"],\n  "properties": {\n    "timeoutMs": { "type": "integer", "minimum": 100 }\n  }\n}'
  const check = (checked: boolean, set: (v: boolean) => void, title: string, desc: string) => (
    <label className={cn('flex items-start gap-2.5 rounded-lg border p-3.5 text-sm transition-colors', isOwner ? 'cursor-pointer hover:bg-muted/40' : 'cursor-not-allowed opacity-70')}>
      <Checkbox className="mt-0.5" disabled={!isOwner} checked={checked} onCheckedChange={v => set(v === true)} />
      <span><span className="font-medium">{title}</span> <span className="text-muted-foreground">· {desc}</span></span>
    </label>
  )
  return (
    <div className="max-w-3xl p-5">
      <Field label="描述"><Input disabled={!isOwner} value={f.description} onChange={e => setF({ ...f, description: e.target.value })} /></Field>
      <Field label={n.format === 'prompt' ? '变量声明' : 'JSON Schema 校验'} hint={schemaHint(n.format)}>
        <Textarea className="min-h-[200px] font-mono text-[13px] leading-relaxed" disabled={!isOwner || n.format === 'text'} value={f.schema} onChange={e => setF({ ...f, schema: e.target.value })} placeholder={n.format === 'text' ? 'text 格式不支持 Schema' : sample} spellCheck={false} />
      </Field>
      <div className="mb-4">{check(f.requireApproval, v => setF({ ...f, requireApproval: v }), '发布需要审批', '发布前要由另一位负责人批准（四眼原则）')}</div>
      {!n.linkApp && n.name !== 'application' && (
        <FieldGroup hint={n.public ? (s.consumers?.length ? `已被 ${s.consumers.join('、')} 关联，这些应用都取消关联后才能改回普通命名空间或删除。` : '还没有应用关联。') : undefined}>
          {check(f.public, v => setF({ ...f, public: v }), '公共命名空间', '其他应用可以关联它，并按应用覆盖部分配置')}
        </FieldGroup>
      )}
      {n.linkApp && <Banner tone="indigo">这是关联自 <b className="font-semibold">{n.linkApp}</b> 的公共命名空间。Schema 在公共命名空间和这里都会检查：先按这里的 Schema 检查覆盖部分，再按公共 Schema 检查合并后的结果。</Banner>}
      {err && <Banner tone="red">{err}</Banner>}
      {isOwner ? (
        <div className="mt-6 flex flex-wrap items-center gap-2 border-t pt-5">
          <Button disabled={busy} onClick={() => { setErr(''); run(() => put(`/api/apps/${enc(s.scope.app)}/namespaces/${enc(n.name)}`, f), '设置已保存').then(onChanged).catch(e => e instanceof ApiError && setErr(e.message)) }}>保存设置</Button>
          {n.name !== 'application' && <Button variant="destructive-outline" className="ml-auto" onClick={() => setDeleting(true)}><Icon name="trash" />{n.linkApp ? '取消关联' : '删除命名空间'}</Button>}
        </div>
      ) : <div className="mt-2 text-sm text-muted-foreground">只有应用负责人可以修改这些设置。</div>}
      {deleting && <Confirm title={n.linkApp ? `取消关联 ${n.name}？` : `删除命名空间 ${n.name}？`} danger okText={n.linkApp ? '取消关联' : '永久删除'}
        body={n.linkApp ? '本应用里写的覆盖配置和发布历史会被删除，客户端将再也拉不到这个命名空间。公共命名空间本身不受影响。此操作不能撤销。' : '所有环境里这个命名空间的草稿、发布历史和灰度都会被删除，客户端将再也拉不到它。此操作不能撤销。'}
        onOk={() => run(() => del(`/api/apps/${enc(s.scope.app)}/namespaces/${enc(n.name)}`), n.linkApp ? '已取消关联' : '命名空间已删除').then(onChanged)} onClose={() => setDeleting(false)} />}
    </div>
  )
}
