import { ChangeEvent, useMemo, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { Env, get, post } from '../api'
import { Topbar } from '../App'
import { actionName, Bundle, ConflictMode, downloadBundle, exportFileName, ImportReport, keyDelta, kindLabel, MIN_PASSPHRASE, parseBundle, summarize } from '../backup'
import { Banner, Confirm, Content, Empty, Field, FieldGroup, fmtTime, Icon, KV, PageHeader, Segmented, Tag, useAction, useLoad } from '../ui'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'

/** App settings card: export one app (some or all environments) to a file. */
export function ExportCard({ app }: { app: string }) {
  const envs = useLoad(() => get<Env[]>('/api/envs'), [])
  const [picked, setPicked] = useState<string[]>([])
  const [drafts, setDrafts] = useState(false)
  const [withSecrets, setWithSecrets] = useState(false)
  const [pass, setPass] = useState('')
  const [pass2, setPass2] = useState('')
  const { busy, run } = useAction()
  const passBad = withSecrets && (pass.length < MIN_PASSPHRASE || pass !== pass2)
  const doExport = () => run(async () => {
    const b = await post<Bundle>('/api/export', { apps: [app], envs: picked, drafts, passphrase: withSecrets ? pass : '' })
    downloadBundle(b, exportFileName(b))
    return b
  }, '已导出')
  const toggle = (name: string, on: boolean) => setPicked(p => on ? [...p, name] : p.filter(x => x !== name))
  return (
    <div className="space-y-6">
      <Card>
        <CardHeader>
          <CardTitle className="text-base">导出配置</CardTitle>
          <CardDescription className="leading-relaxed">
            把这个应用的命名空间、各环境各集群的当前发布版本、成员和发布窗口导出成一个文件，可以导入到这套或另一套 Dbollo，用于误删恢复、搬迁集群和灾备。
            只有最新的发布版本会导出，发布历史、灰度、审批记录、令牌和 Webhook 不导出。
          </CardDescription>
        </CardHeader>
        <CardContent className="max-w-[680px]">
          <FieldGroup label="环境" hint="不选就导出全部环境。">
            <div className="flex flex-wrap gap-4">
              {(envs.data ?? []).map(e => (
                <label key={e.name} className="flex cursor-pointer items-center gap-2 text-sm">
                  <Checkbox checked={picked.includes(e.name)} onCheckedChange={v => toggle(e.name, v === true)} />{e.name}
                  {e.protected && <Tag tone="amber">受保护</Tag>}
                </label>
              ))}
            </div>
          </FieldGroup>
          <label className="mb-3 flex cursor-pointer items-center gap-2 text-sm">
            <Checkbox checked={drafts} onCheckedChange={v => setDrafts(v === true)} />也导出还没发布的草稿
          </label>
          <label className="mb-3 flex cursor-pointer items-center gap-2 text-sm">
            <Checkbox checked={withSecrets} onCheckedChange={v => setWithSecrets(v === true)} />导出敏感配置的值（用口令加密）
          </label>
          {withSecrets ? (
            <div className="ml-6 max-w-sm">
              <Field label="口令" hint={`至少 ${MIN_PASSPHRASE} 个字符。导入时要用同一个口令，Dbollo 不保存它，忘了就解不开。`}>
                <Input type="password" autoComplete="new-password" value={pass} onChange={e => setPass(e.target.value)} />
              </Field>
              <Field label="再输一次">
                <Input type="password" autoComplete="new-password" value={pass2} onChange={e => setPass2(e.target.value)} />
              </Field>
            </div>
          ) : (
            <p className="ml-6 text-sm leading-relaxed text-muted-foreground">不加密时文件里只有敏感配置的 key，没有值。导入到已有这些 key 的实例时保留原值，否则要手工填写。</p>
          )}
          <Banner tone="amber" className="mt-4">文件里的普通配置是明文，请像对待数据库备份一样保管。导出会记入审计日志。</Banner>
        </CardContent>
        <CardFooter className="justify-between gap-3 border-t bg-muted/30 px-6 py-4">
          <Link to="/import" className="text-sm text-muted-foreground underline-offset-4 hover:text-foreground hover:underline">导入导出文件</Link>
          <Button disabled={busy || passBad} onClick={() => doExport().catch(() => {})}><Icon name="download" />导出</Button>
        </CardFooter>
      </Card>
    </div>
  )
}

const conflictOptions = [['skip', '保留目标内容'], ['overwrite', '覆盖'], ['fail', '有冲突就不导入']] as const
const conflictHint: Record<ConflictMode, string> = {
  skip: '目标里已有不同内容的配置、命名空间或成员保持不变，只导入新的部分。',
  overwrite: '目标里已有不同内容的用导出文件覆盖，包括别人还没发布的草稿。格式、审批要求和公共设置不会被放宽。',
  fail: '只要有一处冲突或错误，整个导入都不写入。',
}

/** The Import page: pick a file, preview the changes, then import. */
export default function ImportPage() {
  const fileRef = useRef<HTMLInputElement>(null)
  const [fileName, setFileName] = useState('')
  const [bundle, setBundle] = useState<Bundle | null>(null)
  const [fileError, setFileError] = useState('')
  const [conflict, setConflict] = useState<ConflictMode>('skip')
  const [publish, setPublish] = useState(false)
  const [pass, setPass] = useState('')
  const [skipMembers, setSkipMembers] = useState(false)
  const [skipPolicies, setSkipPolicies] = useState(false)
  const [apps, setApps] = useState<string[]>([])
  const [envMap, setEnvMap] = useState<Record<string, string>>({})
  const [plan, setPlan] = useState<ImportReport | null>(null)
  const [result, setResult] = useState<ImportReport | null>(null)
  const [confirming, setConfirming] = useState(false)
  const { busy, run } = useAction()
  const info = useMemo(() => bundle && summarize(bundle), [bundle])

  const pick = async (e: ChangeEvent<HTMLInputElement>) => {
    const f = e.target.files?.[0]
    setPlan(null); setResult(null); setBundle(null); setFileError('')
    if (!f) return
    setFileName(f.name)
    try {
      const b = parseBundle(await f.text())
      setBundle(b)
      setApps(b.apps.map(a => a.id))
      setEnvMap(Object.fromEntries(b.envs.map(x => [x.name, x.name])))
    } catch (err) {
      setFileError(err instanceof Error ? err.message : String(err))
    }
  }
  const options = (dryRun: boolean) => ({
    dryRun, conflict, publish, passphrase: pass, skipMembers, skipPolicies,
    apps: bundle && apps.length === bundle.apps.length ? [] : apps,
    envMap: Object.fromEntries(Object.entries(envMap).filter(([k, v]) => v.trim() && v.trim().toUpperCase() !== k).map(([k, v]) => [k, v.trim().toUpperCase()])),
  })
  // any change of options makes the preview stale
  const stale = (f: () => void) => { f(); setPlan(null); setResult(null) }
  const preview = () => run(async () => setPlan(await post<ImportReport>('/api/import', { bundle, options: options(true) })))
  const apply = () => run(async () => { const r = await post<ImportReport>('/api/import', { bundle, options: options(false) }); setResult(r); setPlan(null); return r })
  const encrypted = bundle?.secrets.mode === 'encrypted' && bundle.secrets.count > 0

  return (
    <>
      <Topbar><b>导入配置</b></Topbar>
      <Content>
        <div className="max-w-[1100px]">
          <PageHeader title="导入配置" description="把 dbollo export 或应用设置里导出的文件导入这套 Dbollo。先预演看清会改什么，再导入。" />
          <div className="space-y-6">
            <Card>
              <CardHeader><CardTitle className="text-base">导出文件</CardTitle></CardHeader>
              <CardContent>
                <input ref={fileRef} type="file" accept=".json,application/json" className="hidden" onChange={e => { pick(e); e.target.value = '' }} />
                <div className="flex flex-wrap items-center gap-3">
                  <Button variant="outline" onClick={() => fileRef.current?.click()}><Icon name="upload" />选择文件</Button>
                  {fileName && <span className="text-sm text-muted-foreground">{fileName}</span>}
                </div>
                {fileError && <Banner tone="red" className="mt-4 mb-0">{fileError}</Banner>}
                {bundle && info && (
                  <KV className="mt-5" items={[
                    ['导出时间', `${fmtTime(bundle.exportedAt)}，导出人 ${bundle.exportedBy}${bundle.server ? `，Dbollo ${bundle.server}` : ''}`],
                    ['内容', `${info.apps} 个应用、${info.envs} 个环境、${info.configs} 份配置${info.drafts ? `（${info.drafts} 份带未发布草稿）` : ''}`],
                    ['敏感配置', info.secrets === 0 ? '没有' : encrypted ? `${info.secrets} 个，已用口令加密` : `${info.secrets} 个，没有导出值`],
                  ]} />
                )}
              </CardContent>
            </Card>

            {bundle && (
              <Card>
                <CardHeader><CardTitle className="text-base">导入方式</CardTitle></CardHeader>
                <CardContent className="max-w-[760px]">
                  {bundle.apps.length > 1 && (
                    <FieldGroup label="应用">
                      <div className="flex flex-wrap gap-4">
                        {bundle.apps.map(a => (
                          <label key={a.id} className="flex cursor-pointer items-center gap-2 text-sm">
                            <Checkbox checked={apps.includes(a.id)} onCheckedChange={v => stale(() => setApps(p => v === true ? [...p, a.id] : p.filter(x => x !== a.id)))} />
                            <span className="font-mono">{a.id}</span>
                          </label>
                        ))}
                      </div>
                    </FieldGroup>
                  )}
                  <FieldGroup label="环境对应" hint="导出文件里的环境导入到目标实例的哪个环境，默认同名。">
                    <div className="grid max-w-md grid-cols-[6rem_1fr] items-center gap-x-3 gap-y-2">
                      {bundle.envs.map(x => (
                        <div key={x.name} className="contents">
                          <span className="font-mono text-sm">{x.name} →</span>
                          <Input className="h-8 font-mono" value={envMap[x.name] ?? ''} onChange={e => stale(() => setEnvMap({ ...envMap, [x.name]: e.target.value }))} />
                        </div>
                      ))}
                    </div>
                  </FieldGroup>
                  <FieldGroup label="已有内容不同时" hint={conflictHint[conflict]}>
                    <Segmented value={conflict} onChange={v => stale(() => setConflict(v))} options={conflictOptions} />
                  </FieldGroup>
                  <label className="mb-1 flex cursor-pointer items-center gap-2 text-sm">
                    <Checkbox checked={publish} onCheckedChange={v => stale(() => setPublish(v === true))} />导入后直接发布
                  </label>
                  <p className="mb-4 ml-6 text-sm leading-relaxed text-muted-foreground">
                    {publish
                      ? '需要审批的命名空间会提交发布申请；不在发布窗口、正在冻结或有进行中的灰度时留在草稿里，不会被绕过。'
                      : '只写入草稿，客户端拿到的配置不变，检查后在命名空间页面发布。'}
                  </p>
                  <label className="mb-3 flex cursor-pointer items-center gap-2 text-sm">
                    <Checkbox checked={skipMembers} onCheckedChange={v => stale(() => setSkipMembers(v === true))} />不导入成员和环境授权
                  </label>
                  <label className="mb-4 flex cursor-pointer items-center gap-2 text-sm">
                    <Checkbox checked={skipPolicies} onCheckedChange={v => stale(() => setSkipPolicies(v === true))} />不导入发布窗口
                  </label>
                  {encrypted && (
                    <Field label="口令" className="max-w-sm" hint="导出时设的口令，用来解开敏感值。不填的话已有的敏感值保留，新的要手工填写。">
                      <Input type="password" autoComplete="off" value={pass} onChange={e => stale(() => setPass(e.target.value))} />
                    </Field>
                  )}
                </CardContent>
                <CardFooter className="justify-end gap-3 border-t bg-muted/30 px-6 py-4">
                  <Button variant="outline" disabled={busy || apps.length === 0} onClick={() => preview().catch(() => {})}><Icon name="eye" />预演</Button>
                  <Button disabled={busy || !plan || plan.aborted !== undefined || (conflict === 'fail' && !plan.ok)} onClick={() => setConfirming(true)}>
                    <Icon name="upload" />开始导入
                  </Button>
                </CardFooter>
              </Card>
            )}

            {plan && <ReportCard title="预演结果" report={plan} />}
            {result && <ReportCard title="导入结果" report={result} />}
            {!bundle && !fileError && <Empty icon="inbox" title="还没有选择文件">导出文件可以在应用设置的「备份与迁移」里导出，也可以用 <code className="font-mono">dbollo export</code> 命令导出。</Empty>}
          </div>
        </div>
      </Content>
      {confirming && plan && (
        <Confirm title={publish ? '导入并发布？' : '导入到草稿？'} okText="开始导入"
          body={`会按预演结果新建 ${plan.summary.create ?? 0} 项、更新 ${plan.summary.update ?? 0} 项${publish ? '，并发布有变化的配置' : '，配置只写入草稿'}。导入会记入审计日志。`}
          onOk={() => apply()} onClose={() => setConfirming(false)} />
      )}
    </>
  )
}

function ReportCard({ title, report }: { title: string; report: ImportReport }) {
  const [all, setAll] = useState(false)
  const rows = report.actions.filter(a => all || a.action !== 'unchanged')
  const order = ['create', 'update', 'unchanged', 'skip', 'conflict', 'error'] as const
  return (
    <Card>
      <CardHeader className="flex-row items-start gap-4 space-y-0">
        <div className="min-w-0 space-y-1.5">
          <CardTitle className="text-base">{title}</CardTitle>
          <CardDescription className="flex flex-wrap gap-1.5">
            {order.filter(k => report.summary[k]).map(k => <Tag key={k} tone={actionName[k][1]}>{actionName[k][0]} {report.summary[k]}</Tag>)}
          </CardDescription>
        </div>
        <label className="ml-auto flex shrink-0 cursor-pointer items-center gap-2 text-sm text-muted-foreground">
          <Checkbox checked={all} onCheckedChange={v => setAll(v === true)} />显示没有变化的项
        </label>
      </CardHeader>
      <CardContent>
        {report.aborted && <Banner tone="red">{report.aborted}</Banner>}
        {!report.aborted && report.dryRun && report.ok && <Banner tone="green">预演通过，可以开始导入。已经导入过的部分再导入一次不会重复改动。</Banner>}
        {!report.aborted && !report.ok && <Banner tone="amber">有冲突或错误，详见下表。修好后可以再导入一次，已经导入的部分不会重复改动。</Banner>}
        {report.warnings.map((w, i) => <Banner key={i} tone="blue">{w}</Banner>)}
        {rows.length === 0 ? <Empty icon="check" title="没有需要改动的内容" /> : (
          <div className="overflow-x-auto rounded-lg border">
            <Table>
              <TableHeader>
                <TableRow><TableHead className="w-20">动作</TableHead><TableHead className="w-24">类型</TableHead><TableHead>对象</TableHead><TableHead>说明</TableHead></TableRow>
              </TableHeader>
              <TableBody>
                {rows.map((a, i) => (
                  <TableRow key={i}>
                    <TableCell><Tag tone={actionName[a.action][1]}>{actionName[a.action][0]}</Tag></TableCell>
                    <TableCell className="text-muted-foreground">{kindLabel[a.kind]}</TableCell>
                    <TableCell className="font-mono text-[12.5px]">{a.target}</TableCell>
                    <TableCell className="text-sm leading-relaxed">
                      {[keyDelta(a), a.publish && report.dryRun ? '将发布' : '', a.detail,
                        a.missingSecrets?.length ? `缺少敏感值：${a.missingSecrets.join('、')}` : '', a.result].filter(Boolean).join('；')}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        )}
      </CardContent>
    </Card>
  )
}
