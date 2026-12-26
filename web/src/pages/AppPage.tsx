import { useEffect, useState } from 'react'
import { Link, useParams, useSearchParams } from 'react-router-dom'
import { App, enc, Env, get, isItemFormat, Namespace, post, PublicNamespace } from '../api'
import { Topbar } from '../App'
import { AppIcon, Content, Empty, Field, FieldGroup, Icon, Modal, PageHeader, roleName, Segmented, Tag, useAction, useLoad } from '../ui'
import NamespacePanel from './NamespacePanel'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { Skeleton } from '@/components/ui/skeleton'

export default function AppPage() {
  const { app = '' } = useParams()
  const [sp, setSp] = useSearchParams()
  const appQ = useLoad(() => get<App>(`/api/apps/${enc(app)}`), [app])
  const envs = useLoad(() => get<Env[]>('/api/envs'), [])
  const nss = useLoad(() => get<Namespace[]>(`/api/apps/${enc(app)}/namespaces`), [app])
  const env = sp.get('env') || envs.data?.[0]?.name || ''
  const cluster = sp.get('cluster') || 'default'
  const ns = sp.get('ns') || nss.data?.[0]?.name || ''
  const clusters = useLoad(() => (env ? get<string[]>(`/api/apps/${enc(app)}/envs/${enc(env)}/clusters`) : Promise.resolve([])), [app, env])
  const [newNs, setNewNs] = useState(false)
  const [newCluster, setNewCluster] = useState(false)
  const [link, setLink] = useState(false)
  const set = (k: string, v: string) => { const n = new URLSearchParams(sp); n.set(k, v); if (k === 'env') n.delete('cluster'); setSp(n, { replace: true }) }
  const a = appQ.data
  const isOwner = a?.role === 'owner'

  useEffect(() => { document.title = `${a?.name || app} · Dbollo` }, [a, app])

  if (appQ.error) return <><Topbar><Link to="/apps">应用</Link></Topbar><Content><Card><Empty icon="lock" title={appQ.error} /></Card></Content></>
  return (
    <>
      <Topbar><Link to="/apps">应用</Link><span>/</span><b>{a?.name || app}</b></Topbar>
      <Content>
        <PageHeader
          icon={<AppIcon id={app} size={44} className="rounded-xl" />}
          title={a?.name || app}
          description={
            <span className="flex flex-wrap items-center gap-2">
              <span className="font-mono text-[13px]">{app}</span>
              {a?.role && <Tag>{roleName[a.role]}</Tag>}
              {a?.description && <span>· {a.description}</span>}
            </span>
          }
          actions={<>
            {isOwner && <Button variant="outline" onClick={() => setLink(true)}><Icon name="copy" />关联公共命名空间</Button>}
            {isOwner && <Button variant="outline" onClick={() => setNewNs(true)}><Icon name="plus" />命名空间</Button>}
            <Button asChild variant="outline"><Link to={`/apps/${app}/settings`}><Icon name="settings" />应用设置</Link></Button>
          </>}
        />

        <div className="mb-6 flex flex-wrap items-center gap-x-6 gap-y-3">
          {envs.data ? (
            <Segmented value={env} onChange={v => set('env', v)} options={envs.data.map(e => [e.name, (
              <span className="inline-flex items-center gap-1.5" title={e.description}>
                {e.name}
                {e.protected && <span title="受保护环境" className="size-1.5 rounded-full bg-amber-500 dark:bg-amber-400" />}
              </span>
            )] as const)} />
          ) : <Skeleton className="h-9 w-56 rounded-lg" />}
          <div className="flex items-center gap-2">
            <span className="text-sm text-muted-foreground">集群</span>
            <NativeSelect wrapperClassName="w-auto min-w-[150px]" className="font-mono text-[13px]" value={cluster} onChange={e => set('cluster', e.target.value)}>
              {(clusters.data || ['default']).map(c => <option key={c} value={c}>{c}</option>)}
            </NativeSelect>
            {isOwner && <Button variant="outline" size="icon" title="新建集群" aria-label="新建集群" onClick={() => setNewCluster(true)}><Icon name="plus" /></Button>}
          </div>
        </div>

        <div className="grid items-start gap-6 lg:grid-cols-[260px_minmax(0,1fr)]">
          <Card className="overflow-hidden lg:sticky lg:top-20">
            <div className="flex items-center justify-between border-b px-4 py-3">
              <span className="text-xs font-medium uppercase tracking-wider text-muted-foreground">命名空间</span>
              {nss.data && <span className="text-xs tabular-nums text-muted-foreground">{nss.data.length}</span>}
            </div>
            <nav className="flex flex-col gap-0.5 p-2">
              {!nss.data && [0, 1, 2].map(i => <Skeleton key={i} className="h-9 rounded-md" />)}
              {nss.data?.map(n => {
                const on = n.name === ns
                return (
                  <button key={n.name} type="button" onClick={() => set('ns', n.name)} aria-current={on ? 'page' : undefined}
                    className={cn('flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 text-left text-sm transition-colors hover:bg-accent/60 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring',
                      on ? 'bg-accent font-medium text-accent-foreground' : 'text-foreground/80')}>
                    <Icon name={isItemFormat(n.format) ? 'list' : 'code'} size={15} className={cn('shrink-0', on ? 'text-foreground' : 'text-muted-foreground')} />
                    <span className="min-w-0 flex-1 truncate">{n.name}</span>
                    {n.requireApproval && <span title="发布需要审批" className="text-muted-foreground"><Icon name="check" size={12} /></span>}
                    {n.public && <Tag tone="blue" className="px-1.5 py-0 text-[10.5px]" title="其他应用可以关联并覆盖">公共</Tag>}
                    {n.linkApp && <Tag tone="indigo" className="px-1.5 py-0 text-[10.5px]" title={`继承 ${n.linkApp} 的公共配置，这里只写要覆盖的部分`}>关联</Tag>}
                    <span className="shrink-0 font-mono text-[10.5px] font-normal text-muted-foreground">{n.format}</span>
                  </button>
                )
              })}
            </nav>
          </Card>
          {env && ns ? (
            <NamespacePanel key={`${env}/${cluster}/${ns}`} scope={{ app, env, cluster, namespace: ns }} onNamespaceChanged={nss.reload} />
          ) : <Card><Empty icon="list" title="选择一个命名空间" /></Card>}
        </div>
      </Content>
      {newNs && <CreateNamespace app={app} onClose={() => setNewNs(false)} onDone={n => { nss.reload(); set('ns', n) }} />}
      {link && <LinkNamespace app={app} onClose={() => setLink(false)} onDone={n => { nss.reload(); set('ns', n) }} />}
      {newCluster && <CreateCluster app={app} env={env} onClose={() => setNewCluster(false)} onDone={c => { clusters.reload(); set('cluster', c) }} />}
    </>
  )
}

const formatHint: Record<string, string> = {
  properties: 'properties 按 key 逐条管理。',
  json: 'json 作为整篇文档编辑，发布前检查语法。',
  yaml: 'yaml 作为整篇文档编辑，发布前检查语法。',
  text: 'text 作为整篇文本编辑，不做检查。',
  prompt: '每个 key 是一段 Prompt 模板，可以用 {{变量}}。变量要在命名空间设置里声明，用到未声明的变量不能发布。',
  'model-route': '模型路由 JSON：model、temperature、maxTokens、timeoutMs、fallbackModels、tools 等，发布前按内置 Schema 检查，也可以在设置里加自己的约束。',
}

function CreateNamespace({ app, onClose, onDone }: { app: string; onClose: () => void; onDone: (n: string) => void }) {
  const [f, setF] = useState({ name: '', format: 'properties', description: '', public: false })
  const { busy, run } = useAction()
  return (
    <Modal title="新建命名空间" onClose={onClose} footer={<><Button variant="outline" onClick={onClose}>取消</Button>
      <Button disabled={busy || !f.name} onClick={() => run(() => post(`/api/apps/${enc(app)}/namespaces`, f), '命名空间已创建').then(() => { onDone(f.name); onClose() }).catch(() => {})}>创建</Button></>}>
      <Field label="名称"><Input className="font-mono" autoFocus placeholder="datasource" value={f.name} onChange={e => setF({ ...f, name: e.target.value.trim() })} /></Field>
      <FieldGroup label="格式" hint={formatHint[f.format]}>
        <div><Segmented value={f.format} onChange={x => setF({ ...f, format: x })} options={['properties', 'json', 'yaml', 'text'].map(x => [x, <span className="font-mono text-[13px]">{x}</span>] as const)} /></div>
        <div className="mt-2 flex flex-wrap items-center gap-2">
          <span className="text-xs text-muted-foreground">AI 配置</span>
          <Segmented size="sm" value={f.format} onChange={x => setF({ ...f, format: x })} options={['prompt', 'model-route'].map(x => [x, <span className="font-mono">{x}</span>] as const)} />
        </div>
      </FieldGroup>
      <Field label="描述"><Input value={f.description} onChange={e => setF({ ...f, description: e.target.value })} /></Field>
      <FieldGroup className="mb-0" hint="其他应用可以关联它，并按应用覆盖部分配置。公共命名空间的名称在整个实例里唯一，建议加前缀，比如 common.redis。">
        <label className="flex cursor-pointer items-center gap-2 text-sm"><Checkbox checked={f.public} onCheckedChange={v => setF({ ...f, public: v === true })} />设为公共命名空间</label>
      </FieldGroup>
    </Modal>
  )
}

function LinkNamespace({ app, onClose, onDone }: { app: string; onClose: () => void; onDone: (n: string) => void }) {
  const list = useLoad(() => get<PublicNamespace[]>('/api/public-namespaces'), [])
  const [pick, setPick] = useState<PublicNamespace | null>(null)
  const { busy, run } = useAction()
  const items = (list.data || []).filter(p => p.app !== app)
  return (
    <Modal title="关联公共命名空间" description="关联后，这个应用会读到公共命名空间的已发布配置。需要不同的值时，在本应用里写同名配置并发布即可覆盖；没写的配置一直跟随公共配置。" onClose={onClose} footer={<><Button variant="outline" onClick={onClose}>取消</Button>
      <Button disabled={busy || !pick} onClick={() => pick && run(() => post(`/api/apps/${enc(app)}/links`, { app: pick.app, namespace: pick.name }), '已关联').then(() => { onDone(pick.name); onClose() }).catch(() => {})}>关联</Button></>}>
      {!list.data ? null : items.length === 0 ? <Empty icon="copy" title="还没有可以关联的公共命名空间" /> : (
        <div role="radiogroup" className="flex flex-col gap-2">
          {items.map(p => {
            const done = p.links.includes(app)
            const on = pick === p
            return (
              <label key={p.app + '/' + p.name}
                className={cn('flex items-start gap-3 rounded-lg border p-3.5 transition-colors',
                  done ? 'cursor-not-allowed opacity-55' : 'cursor-pointer hover:bg-muted/50',
                  on && 'border-foreground/30 bg-muted/60 ring-1 ring-foreground/10')}>
                <input type="radio" name="pub" className="mt-1 size-4 shrink-0 accent-foreground" disabled={done} checked={on} onChange={() => setPick(p)} />
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="font-mono text-[13px] font-semibold">{p.name}</span>
                    <span className="font-mono text-[11px] text-muted-foreground">{p.format}</span>
                    {done && <Tag>已关联</Tag>}
                  </div>
                  <div className="mt-1 text-xs text-muted-foreground">{p.appName || p.app}{p.description && ' · ' + p.description} · {p.links.length} 个应用在用</div>
                </div>
              </label>
            )
          })}
        </div>
      )}
    </Modal>
  )
}

function CreateCluster({ app, env, onClose, onDone }: { app: string; env: string; onClose: () => void; onDone: (c: string) => void }) {
  const [name, setName] = useState('')
  const { busy, run } = useAction()
  return (
    <Modal title={`在 ${env} 新建集群`} onClose={onClose} footer={<><Button variant="outline" onClick={onClose}>取消</Button>
      <Button disabled={busy || !name} onClick={() => run(() => post(`/api/apps/${enc(app)}/envs/${enc(env)}/clusters`, { name }), '集群已创建').then(() => { onDone(name); onClose() }).catch(() => {})}>创建</Button></>}>
      <Field className="mb-0" label="集群名" hint="集群里没有发布过的命名空间，客户端会自动读取 default 集群的配置。">
        <Input className="font-mono" autoFocus placeholder="shanghai-az1" value={name} onChange={e => setName(e.target.value.trim())} />
      </Field>
    </Modal>
  )
}
