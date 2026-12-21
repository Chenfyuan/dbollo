import { useEffect, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { App, CompareRow, enc, Env, get, Namespace, post } from '../api'
import { Topbar } from '../App'
import { Confirm, Content, Empty, FieldGroup, Icon, PageHeader, Segmented, useAction, useLoad } from '../ui'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import { NativeSelect } from '@/components/ui/native-select'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'

export default function Compare() {
  const apps = useLoad(() => get<App[]>('/api/apps'), [])
  const envs = useLoad(() => get<Env[]>('/api/envs'), [])
  const [sp] = useSearchParams()
  const [app, setApp] = useState(sp.get('app') || '')
  const [ns, setNs] = useState(sp.get('ns') || 'application')
  const [left, setLeft] = useState(sp.get('from') || 'DEV')
  const [right, setRight] = useState(sp.get('to') || 'FAT')
  const [lc, setLc] = useState('default')
  const [rc, setRc] = useState('default')
  const [source, setSource] = useState<'release' | 'draft'>('release')
  const [onlyDiff, setOnlyDiff] = useState(true)
  const [sel, setSel] = useState<string[]>([])
  const [syncing, setSyncing] = useState(false)
  const { run } = useAction()
  useEffect(() => { if (!app && apps.data?.length) setApp(apps.data[0].id) }, [apps.data]) // eslint-disable-line
  const nss = useLoad(() => (app ? get<Namespace[]>(`/api/apps/${enc(app)}/namespaces`) : Promise.resolve([])), [app])
  const lcs = useLoad(() => (app ? get<string[]>(`/api/apps/${enc(app)}/envs/${left}/clusters`) : Promise.resolve(['default'])), [app, left])
  const rcs = useLoad(() => (app ? get<string[]>(`/api/apps/${enc(app)}/envs/${right}/clusters`) : Promise.resolve(['default'])), [app, right])
  const q = `app=${enc(app)}&ns=${enc(ns)}&leftEnv=${left}&rightEnv=${right}&leftCluster=${lc}&rightCluster=${rc}&source=${source}`
  const rows = useLoad(() => (app && ns ? get<CompareRow[]>('/api/compare?' + q) : Promise.resolve([])), [q])
  useEffect(() => setSel([]), [q])
  const shown = (rows.data || []).filter(r => !onlyDiff || !r.same)
  const diffCount = (rows.data || []).filter(r => !r.same).length
  const sel_ = (k: string) => setSel(s => s.includes(k) ? s.filter(x => x !== k) : [...s, k])
  const selectable = shown.filter(r => !r.same && r.inLeft && !r.secret)
  const missing = <span className="italic text-muted-foreground/70">（不存在）</span>
  return (
    <>
      <Topbar><b>环境对比</b></Topbar>
      <Content>
        <PageHeader title="环境对比与同步" description="比较同一命名空间在两个环境或集群里的配置，把需要的 key 同步到目标环境的草稿（不会直接发布）。" />
        <Card className="mb-6 p-5">
          <div className="flex flex-wrap items-end gap-4">
            <Sel label="应用" value={app} onChange={setApp} opts={(apps.data || []).map(a => [a.id, a.name ? `${a.name} (${a.id})` : a.id])} wide />
            <Sel label="命名空间" value={ns} onChange={setNs} opts={(nss.data || []).map(n => [n.name, n.name])} />
            <div className="flex items-end gap-2 rounded-lg border bg-muted/30 p-2">
              <Sel label="源环境" value={left} onChange={setLeft} opts={(envs.data || []).map(e => [e.name, e.name])} />
              <Sel label="源集群" value={lc} onChange={setLc} opts={(lcs.data || ['default']).map(c => [c, c])} />
              <div className="grid h-9 place-items-center px-1 text-muted-foreground"><Icon name="compare" /></div>
              <Sel label="目标环境" value={right} onChange={setRight} opts={(envs.data || []).map(e => [e.name, e.name])} />
              <Sel label="目标集群" value={rc} onChange={setRc} opts={(rcs.data || ['default']).map(c => [c, c])} />
            </div>
            <FieldGroup label="比较对象" className="mb-0"><Segmented value={source} onChange={setSource} options={[['release', '线上版本'], ['draft', '草稿']] as const} /></FieldGroup>
          </div>
        </Card>
        <Card>
          <div className="flex flex-wrap items-center gap-3 border-b px-5 py-3.5">
            <h3 className="font-semibold">{diffCount ? `${diffCount} 个 key 不一致` : rows.data ? '两边完全一致' : ''}</h3>
            <div className="ml-auto flex items-center gap-4">
              <label className="flex cursor-pointer items-center gap-2 text-sm"><Checkbox checked={onlyDiff} onCheckedChange={v => setOnlyDiff(v === true)} />只看差异</label>
              <Button disabled={!sel.length} onClick={() => setSyncing(true)}><Icon name="compare" />同步所选到 {right}{sel.length > 0 && ` (${sel.length})`}</Button>
            </div>
          </div>
          {!shown.length ? <Empty icon="check" title={rows.data?.length ? '没有差异' : '两边都没有配置'} /> : (
            <Table>
              <TableHeader><TableRow>
                <TableHead className="w-10"><Checkbox aria-label="全选" checked={sel.length > 0 && sel.length === selectable.length} onCheckedChange={v => setSel(v === true ? selectable.map(r => r.key) : [])} /></TableHead>
                <TableHead>Key</TableHead><TableHead>{left}{lc !== 'default' && ' / ' + lc}</TableHead><TableHead>{right}{rc !== 'default' && ' / ' + rc}</TableHead>
              </TableRow></TableHeader>
              <TableBody>{shown.map(r => (
                <TableRow key={r.key} className={cn(!r.same && (!r.inRight ? 'bg-emerald-50/60 dark:bg-emerald-950/20' : !r.inLeft ? 'bg-red-50/60 dark:bg-red-950/20' : 'bg-amber-50/60 dark:bg-amber-950/20'))}>
                  <TableCell><Checkbox aria-label={'选择 ' + r.key} disabled={r.same || !r.inLeft || r.secret} checked={sel.includes(r.key)} onCheckedChange={() => sel_(r.key)} /></TableCell>
                  <TableCell className="break-all font-mono text-[13px] font-medium">{r.key}{r.secret && <Icon name="lock" size={12} className="ml-1 inline text-muted-foreground" />}</TableCell>
                  <TableCell className="max-w-[480px] whitespace-pre-wrap break-all font-mono text-[13px]">{r.inLeft ? r.left : missing}</TableCell>
                  <TableCell className="max-w-[480px] whitespace-pre-wrap break-all font-mono text-[13px]">{r.inRight ? r.right : missing}</TableCell>
                </TableRow>))}</TableBody>
            </Table>
          )}
        </Card>
      </Content>
      {syncing && <Confirm title={`同步 ${sel.length} 个 key 到 ${right}？`} body={<>会把源环境{source === 'release' ? '线上版本' : '草稿'}里这些 key 的值写入 <b className="text-foreground">{right} / {rc}</b> 的草稿，需要在目标环境确认后再发布。敏感配置不参与同步。</>} okText="同步到草稿"
        onOk={() => run(() => post('/api/sync', { from: { app, env: left, cluster: lc, namespace: ns }, to: { app, env: right, cluster: rc, namespace: ns }, keys: sel, source }), '已同步到目标环境草稿').then(rows.reload)} onClose={() => setSyncing(false)} />}
    </>
  )
}

function Sel({ label, value, onChange, opts, wide }: { label: string; value: string; onChange: (v: string) => void; opts: string[][]; wide?: boolean }) {
  return (
    <label className={cn('flex flex-col gap-2', wide ? 'w-56' : 'w-32')}>
      <span className="text-[13px] font-medium leading-none text-foreground/80">{label}</span>
      <NativeSelect value={value} onChange={e => onChange(e.target.value)}>{opts.map(([v, l]) => <option key={v} value={v}>{l}</option>)}</NativeSelect>
    </label>
  )
}
