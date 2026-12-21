import { useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { App, ApiError, AuditEntry, get, Overview, post } from '../api'
import { Topbar } from '../App'
import { AppIcon, Banner, Content, Empty, Field, Icon, Modal, PageHeader, roleName, Tag, timeAgo, useAction, useLoad } from '../ui'
import { actionText } from './Audit'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'

export default function Dashboard({ appsOnly }: { appsOnly?: boolean }) {
  const apps = useLoad(() => get<App[]>('/api/apps'), [])
  const ov = useLoad(() => (appsOnly ? Promise.resolve(null) : get<Overview>('/api/overview')), [appsOnly])
  const recent = useLoad(() => (appsOnly ? Promise.resolve([]) : get<AuditEntry[]>('/api/audit?limit=8')), [appsOnly])
  const [creating, setCreating] = useState(false)
  const [filter, setFilter] = useState('')
  const list = (apps.data || []).filter(a => !filter || (a.id + a.name + a.description).toLowerCase().includes(filter.toLowerCase()))
  const o = ov.data

  return (
    <>
      <Topbar>{appsOnly ? <b>应用</b> : <b>概览</b>}</Topbar>
      <Content>
        <PageHeader title={appsOnly ? '应用' : '概览'} description={appsOnly ? '你有权限访问的所有应用' : '配置中心的运行状态和最近动态'}
          actions={<Button onClick={() => setCreating(true)}><Icon name="plus" />新建应用</Button>} />
        {o && (
          <div className="mb-8 grid grid-cols-2 gap-4 sm:grid-cols-3 xl:grid-cols-6">
            <Stat l="应用" n={o.apps} icon="apps" /><Stat l="命名空间" n={o.namespaces} icon="list" /><Stat l="今日发布" n={o.releasesToday} icon="rocket" />
            <Stat l="待审批" n={o.openRequests} icon="check" warn={o.openRequests > 0} />
            <Stat l="进行中灰度" n={o.activeGrays} icon="gray" warn={o.activeGrays > 0} />
            <Stat l="在线实例" n={o.onlineInstances} icon="server" sub={`${o.watchers} 个实时连接`} />
          </div>
        )}
        <div className={cn('grid items-start gap-6', !appsOnly && 'xl:grid-cols-[minmax(0,1fr)_360px]')}>
          <div className="min-w-0">
            <div className="mb-3 flex items-center gap-3">
              {!appsOnly && <h2 className="text-base font-semibold">应用</h2>}
              {(apps.data?.length || 0) > 6 && (
                <div className="relative ml-auto w-full max-w-xs">
                  <Icon name="search" size={15} className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-muted-foreground" />
                  <Input className="pl-8" placeholder="筛选应用…" value={filter} onChange={e => setFilter(e.target.value)} />
                </div>
              )}
            </div>
            {!apps.data ? (
              <div className="grid gap-4 sm:grid-cols-2 2xl:grid-cols-3">{[0, 1, 2].map(i => <Skeleton key={i} className="h-[132px] rounded-xl" />)}</div>
            ) : !apps.data.length ? (
              <Card><Empty icon="apps" title="还没有应用">新建一个应用，Dbollo 会为每个环境建好 default 集群和 application 命名空间。<div className="mt-4"><Button onClick={() => setCreating(true)}><Icon name="plus" />新建应用</Button></div></Empty></Card>
            ) : (
              <div className="grid gap-4 sm:grid-cols-2 2xl:grid-cols-3">
                {list.map(a => (
                  <Link key={a.id} to={`/apps/${a.id}`} className="group">
                    <Card className="flex h-full flex-col gap-3 p-5 transition-all group-hover:border-foreground/20 group-hover:shadow-md">
                      <div className="flex items-center gap-3">
                        <AppIcon id={a.id} />
                        <div className="min-w-0 flex-1">
                          <div className="truncate font-medium">{a.name || a.id}</div>
                          <div className="truncate font-mono text-xs text-muted-foreground">{a.id}</div>
                        </div>
                        {a.role && <Tag>{roleName[a.role] || a.role}</Tag>}
                      </div>
                      <div className="line-clamp-2 min-h-[20px] text-sm text-muted-foreground">{a.description || <span className="text-muted-foreground/60">暂无描述</span>}</div>
                      <div className="mt-auto flex items-center gap-2 border-t pt-3 text-xs text-muted-foreground">
                        <span>{a.namespaces} 个命名空间</span><span className="text-muted-foreground/40">·</span><span className="truncate">负责人 {a.owner}</span>
                        {a.clientAuth && <Tag tone="indigo" className="ml-auto"><Icon name="lock" size={11} />客户端鉴权</Tag>}
                      </div>
                    </Card>
                  </Link>
                ))}
              </div>
            )}
          </div>
          {!appsOnly && (
            <Card>
              <CardHeader className="flex-row items-center space-y-0 pb-2">
                <CardTitle className="text-base">最近动态</CardTitle>
                <Button asChild variant="ghost" size="sm" className="ml-auto -mr-2 text-muted-foreground"><Link to="/audit">全部</Link></Button>
              </CardHeader>
              <CardContent className="pb-4">
                {recent.data && !recent.data.length && <div className="py-4 text-sm text-muted-foreground">暂无动态</div>}
                <ol className="relative">
                  {recent.data?.map((r, i) => (
                    <li key={r.id} className="relative flex gap-3 pb-4 last:pb-0">
                      {i < recent.data!.length - 1 && <span className="absolute left-[11px] top-7 h-[calc(100%-1.25rem)] w-px bg-border" />}
                      <div className="grid size-6 shrink-0 place-items-center rounded-full bg-muted text-[11px] font-semibold text-muted-foreground ring-4 ring-card">{r.actor.slice(0, 1).toUpperCase()}</div>
                      <div className="min-w-0 text-sm">
                        <div className="leading-snug"><span className="font-medium">{r.actor}</span> <span className="text-muted-foreground">{actionText(r.action)}</span> {r.app && <Link to={`/apps/${r.app}`} className="font-mono text-[13px] font-medium hover:underline">{r.app}</Link>}</div>
                        <div className="mt-0.5 truncate text-xs text-muted-foreground">{[[r.env, r.cluster !== 'default' ? r.cluster : '', r.namespace].filter(Boolean).join(' / '), timeAgo(r.ts)].filter(Boolean).join(' · ')}</div>
                      </div>
                    </li>
                  ))}
                </ol>
              </CardContent>
            </Card>
          )}
        </div>
      </Content>
      {creating && <CreateApp onClose={() => setCreating(false)} />}
    </>
  )
}

function Stat({ l, n, sub, warn, icon }: { l: string; n: number; sub?: string; warn?: boolean; icon: string }) {
  return (
    <Card className="p-4">
      <div className="flex items-center justify-between text-sm text-muted-foreground">{l}<Icon name={icon} size={15} className={cn('text-muted-foreground/70', warn && 'text-amber-500')} /></div>
      <div className={cn('mt-2 text-3xl font-semibold tabular-nums tracking-tight', warn && 'text-amber-600 dark:text-amber-400')}>{n}</div>
      {sub && <div className="mt-1 text-xs text-muted-foreground">{sub}</div>}
    </Card>
  )
}

function CreateApp({ onClose }: { onClose: () => void }) {
  const [f, setF] = useState({ id: '', name: '', description: '' })
  const [err, setErr] = useState('')
  const { busy, run } = useAction()
  const nav = useNavigate()
  const submit = async () => {
    setErr('')
    try {
      await run(() => post('/api/apps', f), '应用已创建')
      nav('/apps/' + f.id)
    } catch (e) { if (e instanceof ApiError) setErr(e.message) }
  }
  return (
    <Modal title="新建应用" description="应用是配置的归属单位，客户端按应用 ID 拉取配置。" onClose={onClose} footer={<><Button variant="outline" onClick={onClose}>取消</Button><Button disabled={busy || !f.id} onClick={submit}>创建</Button></>}>
      <Field label="应用 ID" hint="客户端用它拉取配置，创建后不能修改。小写字母、数字、- 和 _。"><Input className="font-mono" autoFocus placeholder="order-service" value={f.id} onChange={e => setF({ ...f, id: e.target.value.trim() })} /></Field>
      <Field label="名称"><Input placeholder="订单服务" value={f.name} onChange={e => setF({ ...f, name: e.target.value })} /></Field>
      <Field label="描述"><Input value={f.description} onChange={e => setF({ ...f, description: e.target.value })} /></Field>
      {err && <Banner tone="red" className="mb-0">{err}</Banner>}
    </Modal>
  )
}
