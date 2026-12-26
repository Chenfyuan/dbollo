import { ReactNode, useEffect, useState } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom'
import { App, ClientAuthMode, del, enc, Env, get, Member, post, put, Token, User, Webhook } from '../api'
import { Topbar, useSession } from '../App'
import { authModeName, AuthModePicker } from './ClientAuth'
import { AppControls } from './ReleaseControls'
import { ExportCard } from './Backup'
import { lastStatusBadge, WebhookDeliveries } from './WebhookDeliveries'
import { AppIcon, Avatar, Banner, CodeBlock, Confirm, Content, copy, Empty, Field, fmtTime, Icon, KV, Modal, PageHeader, roleName, Tag, timeAgo, useAction, useLoad, useToast } from '../ui'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { Separator } from '@/components/ui/separator'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'

type Tab = 'general' | 'members' | 'controls' | 'tokens' | 'webhooks' | 'backup' | 'access'

const tabs = [['general', '基本信息', 'settings'], ['members', '成员与权限', 'users'], ['controls', '发布管控', 'clock'], ['tokens', '访问令牌', 'key'], ['webhooks', 'Webhook', 'hook'], ['backup', '备份与迁移', 'download'], ['access', '接入指南', 'code']] as const

export default function AppSettings() {
  const { app = '' } = useParams()
  const a = useLoad(() => get<App>(`/api/apps/${enc(app)}`), [app])
  const [sp] = useSearchParams()
  const [tab, setTab] = useState<Tab>(tabs.some(t => t[0] === sp.get('tab')) ? sp.get('tab') as Tab : 'general')
  const isOwner = a.data?.role === 'owner'
  return (
    <>
      <Topbar><Link to="/apps">应用</Link><span>/</span><Link to={`/apps/${app}`}>{a.data?.name || app}</Link><span>/</span><b>设置</b></Topbar>
      <Content>
        <div className="max-w-[1100px]">
        <PageHeader icon={<AppIcon id={app} size={44} />} title="应用设置" description={<span className="font-mono">{app}</span>} />
        <Tabs value={tab} onValueChange={v => setTab(v as Tab)}>
          <div className="-mx-1 mb-6 overflow-x-auto px-1">
            <TabsList>
              {tabs.map(([k, l, i]) => <TabsTrigger key={k} value={k}><Icon name={i} />{l}</TabsTrigger>)}
            </TabsList>
          </div>
          <TabsContent value="general" className="mt-0">{a.data && <General a={a.data} isOwner={isOwner} onSaved={a.reload} />}</TabsContent>
          <TabsContent value="members" className="mt-0"><Members app={app} isOwner={isOwner} /></TabsContent>
          <TabsContent value="controls" className="mt-0"><AppControls app={app} isOwner={isOwner} /></TabsContent>
          <TabsContent value="tokens" className="mt-0"><Tokens app={app} isOwner={isOwner} info={a.data ?? undefined} /></TabsContent>
          <TabsContent value="webhooks" className="mt-0"><Webhooks app={app} isOwner={isOwner} /></TabsContent>
          <TabsContent value="backup" className="mt-0"><ExportCard app={app} /></TabsContent>
          <TabsContent value="access" className="mt-0"><Access app={app} info={a.data ?? undefined} /></TabsContent>
        </Tabs>
        </div>
      </Content>
    </>
  )
}

/** Card title row used by the table tabs: title + description on the left, actions on the right. */
function SectionHead({ title, description, actions }: { title: string; description?: ReactNode; actions?: ReactNode }) {
  return (
    <CardHeader className="flex-row items-start gap-4 space-y-0">
      <div className="min-w-0 space-y-1.5">
        <CardTitle className="text-base">{title}</CardTitle>
        {description && <CardDescription className="leading-relaxed">{description}</CardDescription>}
      </div>
      {actions && <div className="ml-auto flex shrink-0 gap-2">{actions}</div>}
    </CardHeader>
  )
}

function General({ a, isOwner, onSaved }: { a: App; isOwner: boolean; onSaved: () => void }) {
  const [f, setF] = useState<{ name: string; description: string; clientAuthMode: ClientAuthMode }>({ name: a.name, description: a.description, clientAuthMode: a.clientAuthMode })
  const [deleting, setDeleting] = useState(false)
  const [confirming, setConfirming] = useState(false)
  const { busy, run } = useAction()
  const nav = useNavigate()
  const save = () => run(() => put(`/api/apps/${enc(a.id)}`, f), '已保存').then(onSaved)
  // tokenless instances would lose their configuration: say so first
  const risky = f.clientAuthMode === 'enforce' && a.clientAuthMode !== 'enforce' && a.anonymousClients > 0
  const raised = a.clientAuthEffective !== a.clientAuthMode
  return (
    <div className="space-y-6">
      <Card>
        <SectionHead title="基本信息" description="应用的显示名称、描述和客户端访问方式。" />
        <CardContent className="max-w-[680px]">
          <Field label="名称"><Input disabled={!isOwner} value={f.name} onChange={e => setF({ ...f, name: e.target.value })} /></Field>
          <Field label="描述"><Input disabled={!isOwner} value={f.description} onChange={e => setF({ ...f, description: e.target.value })} /></Field>
          <div className="mt-6">
            <div className="mb-1 text-sm font-medium">客户端鉴权</div>
            <p className="mb-3 text-sm leading-relaxed text-muted-foreground">
              客户端用「访问令牌」页创建的 client 令牌证明身份。{a.anonymousClients > 0
                ? <>现在有 <b className="text-amber-600 dark:text-amber-400">{a.anonymousClients} 个在线实例没带令牌</b>，在命名空间的「实例」页里标为“未带令牌”。</>
                : a.clientAuthEffective !== 'enforce' ? '目前没有发现不带令牌的在线实例。' : null}
            </p>
            {raised && <Banner tone="blue">服务端设置了全局下限，这个应用按 <b>{authModeName[a.clientAuthEffective]}</b> 执行（它自己的设置是{authModeName[a.clientAuthMode]}）。</Banner>}
            <AuthModePicker disabled={!isOwner} value={f.clientAuthMode} onChange={m => setF({ ...f, clientAuthMode: m })} />
          </div>
          <Separator className="my-6" />
          <KV items={[['创建时间', fmtTime(a.createdAt)], ['负责人', a.owner]]} />
        </CardContent>
        <CardFooter className="justify-end gap-3 border-t bg-muted/30 px-6 py-4">
          {isOwner
            ? <Button disabled={busy} onClick={() => (risky ? setConfirming(true) : save())}>保存</Button>
            : <span className="mr-auto text-sm text-muted-foreground">只有应用负责人可以修改。</span>}
        </CardFooter>
      </Card>
      {isOwner && (
        <Card className="border-red-200 dark:border-red-900/60">
          <CardHeader className="pb-4">
            <CardTitle className="text-base text-red-600 dark:text-red-400">危险操作</CardTitle>
            <CardDescription>以下操作不可撤销，请谨慎执行。</CardDescription>
          </CardHeader>
          <CardContent>
            <div className="flex flex-wrap items-center gap-4 rounded-lg border border-red-200 bg-red-50 p-4 dark:border-red-900/60 dark:bg-red-950/30">
              <div className="min-w-0 flex-1">
                <div className="text-sm font-medium">删除应用</div>
                <div className="mt-1 text-sm leading-relaxed text-muted-foreground">所有环境的配置、发布历史、令牌和 Webhook 都会被删除，客户端将无法再拉取配置。</div>
              </div>
              <Button variant="destructive" onClick={() => setDeleting(true)}><Icon name="trash" />删除应用</Button>
            </div>
          </CardContent>
        </Card>
      )}
      {confirming && <Confirm title="改成强制鉴权？" okText="仍然改成强制"
        body={`还有 ${a.anonymousClients} 个在线实例没带令牌。改成强制后它们会立刻拉不到新配置（已运行的进程继续用内存和本地缓存里的旧配置）。建议先给它们配好 client 令牌。`}
        onOk={() => save()} onClose={() => setConfirming(false)} />}
      {deleting && <Confirm title={`删除应用 ${a.id}？`} danger okText="永久删除" body="所有环境的配置、发布历史、令牌和 Webhook 都会被删除，客户端将无法再拉取配置。此操作不能撤销。"
        onOk={() => run(() => del(`/api/apps/${enc(a.id)}`), '应用已删除').then(() => nav('/apps'))} onClose={() => setDeleting(false)} />}
    </div>
  )
}

/** The role a member ends up with in one environment (mirrors RoleIn on the server). */
export function effectiveEnvRole(m: Pick<Member, 'role' | 'envRoles'>, env: Env): string {
  if (m.role === 'owner') return 'owner'
  const g = m.envRoles?.[env.name]
  if (g) return g
  return m.role === 'editor' && env.protected ? 'viewer' : m.role
}

function Members({ app, isOwner }: { app: string; isOwner: boolean }) {
  const list = useLoad(() => get<Member[]>(`/api/apps/${enc(app)}/members`), [app])
  const users = useLoad(() => (isOwner ? get<User[]>('/api/users').catch(() => []) : Promise.resolve([] as User[])), [isOwner])
  const envs = useLoad(() => get<Env[]>('/api/envs'), [])
  const [user, setUser] = useState('')
  const [role, setRole] = useState('editor')
  const [grants, setGrants] = useState<Member | null>(null)
  const { busy, run } = useAction()
  const { me } = useSession()
  const set = (u: string, r: string) => run(() => (r ? put(`/api/apps/${enc(app)}/members/${enc(u)}`, { role: r }) : del(`/api/apps/${enc(app)}/members/${enc(u)}`)), r ? '权限已更新' : '已移除').then(list.reload)
  const candidates = (users.data || []).filter(u => !list.data?.some(m => m.username === u.username))
  const protectedEnvs = (envs.data || []).filter(e => e.protected).map(e => e.name)
  return (
    <Card className="overflow-hidden">
      <SectionHead title="成员与权限" description={<>负责人：管理成员、命名空间、令牌，审批发布 · 编辑者：修改和发布配置 · 只读：查看配置和历史（看不到敏感值）。
        {protectedEnvs.length > 0 && <>受保护环境（{protectedEnvs.join('、')}）里编辑者默认只读，需要负责人单独授权才能修改和发布。</>}紫色标签是单独授权。</>} />
      {isOwner && <div className="flex flex-wrap items-center gap-2 border-t bg-muted/30 px-6 py-4">
        <NativeSelect wrapperClassName="w-full max-w-[240px]" value={user} onChange={e => setUser(e.target.value)}><option value="">选择用户…</option>{candidates.map(u => <option key={u.username} value={u.username}>{u.display || u.username} ({u.username})</option>)}</NativeSelect>
        <NativeSelect wrapperClassName="w-[140px]" value={role} onChange={e => setRole(e.target.value)}>{['owner', 'editor', 'viewer'].map(r => <option key={r} value={r}>{roleName[r]}</option>)}</NativeSelect>
        <Button disabled={!user || busy} onClick={() => set(user, role).then(() => setUser(''))}><Icon name="plus" />添加成员</Button>
      </div>}
      <div className="border-t">
        <Table>
          <TableHeader><TableRow className="hover:bg-transparent"><TableHead className="pl-6">成员</TableHead><TableHead>应用角色</TableHead><TableHead className={isOwner ? '' : 'pr-6'}>各环境权限</TableHead>{isOwner && <TableHead className="w-px pr-6" />}</TableRow></TableHeader>
          <TableBody>{list.data?.map(m => (
            <TableRow key={m.username}>
              <TableCell className="pl-6 align-middle">
                <div className="flex items-center gap-3">
                  <Avatar name={m.display || m.username} className={m.disabled ? 'opacity-50' : ''} />
                  <div className="min-w-0">
                    <div className="font-medium">{m.display || m.username}{m.username === me.user && <span className="ml-1 font-normal text-muted-foreground">（你）</span>}{m.disabled && <Tag tone="red" className="ml-2">已停用</Tag>}</div>
                    <div className="font-mono text-xs text-muted-foreground">{m.username}</div>
                  </div>
                </div>
              </TableCell>
              <TableCell className="align-middle">{isOwner
                ? <NativeSelect wrapperClassName="w-[130px]" className="h-8" value={m.role} onChange={e => set(m.username, e.target.value)}>{['owner', 'editor', 'viewer'].map(r => <option key={r} value={r}>{roleName[r]}</option>)}</NativeSelect>
                : <Tag>{roleName[m.role]}</Tag>}</TableCell>
              <TableCell className={isOwner ? 'align-middle' : 'pr-6 align-middle'}>
                {m.role === 'owner' ? <span className="text-sm text-muted-foreground">所有环境完整权限</span> : (
                  <div className="flex flex-wrap items-center gap-1.5">
                    {envs.data?.map(e => {
                      const r = effectiveEnvRole(m, e)
                      const granted = !!m.envRoles?.[e.name]
                      return <Tag key={e.name} tone={r === 'editor' ? (granted ? 'indigo' : 'green') : ''} title={granted ? '单独授权' : e.protected && m.role === 'editor' ? '受保护环境，编辑者默认只读' : '跟随应用角色'}>
                        <span className="font-mono">{e.name}</span>{r === 'editor' ? '可编辑' : '只读'}
                      </Tag>
                    })}
                    {isOwner && <Button variant="ghost" size="sm" className="h-7 px-2 text-muted-foreground" onClick={() => setGrants(m)}><Icon name="edit" size={13} />调整</Button>}
                  </div>)}
              </TableCell>
              {isOwner && <TableCell className="w-px whitespace-nowrap pr-6 text-right align-middle"><Button variant="ghost-destructive" size="sm" onClick={() => set(m.username, '')}>移除</Button></TableCell>}
            </TableRow>))}</TableBody>
        </Table>
      </div>
      {grants && envs.data && <EnvGrants app={app} member={list.data?.find(m => m.username === grants.username) || grants} envs={envs.data} onChanged={list.reload} onClose={() => setGrants(null)} />}
    </Card>
  )
}

function EnvGrants({ app, member: m, envs, onChanged, onClose }: { app: string; member: Member; envs: Env[]; onChanged: () => void; onClose: () => void }) {
  const { busy, run } = useAction()
  const set = (env: string, role: string) => run(() => role
    ? put(`/api/apps/${enc(app)}/members/${enc(m.username)}/envs/${enc(env)}`, { role })
    : del(`/api/apps/${enc(app)}/members/${enc(m.username)}/envs/${enc(env)}`), '环境权限已更新').then(onChanged).catch(() => {})
  return (
    <Modal title={`${m.display || m.username} 的环境权限`} description={`应用角色是「${roleName[m.role]}」。单独授权会在这个环境里替代应用角色。`} onClose={onClose} footer={<Button onClick={onClose}>完成</Button>}>
      <div className="divide-y rounded-lg border">
        {envs.map(e => {
          const base = m.role === 'editor' && e.protected ? 'viewer' : m.role
          return (
            <div key={e.name} className="flex items-center gap-3 px-4 py-2.5">
              <span className="w-14 font-mono text-sm font-semibold">{e.name}</span>
              {e.protected ? <Tag tone="amber"><Icon name="lock" />受保护</Tag> : <span className="text-xs text-muted-foreground">{e.description}</span>}
              <NativeSelect wrapperClassName="ml-auto w-[200px]" className="h-8" disabled={busy} value={m.envRoles?.[e.name] || ''} onChange={ev => set(e.name, ev.target.value)}>
                <option value="">跟随应用角色（{base === 'editor' ? '可编辑' : '只读'}）</option>
                <option value="editor">可编辑</option>
                <option value="viewer">只读</option>
              </NativeSelect>
            </div>)
        })}
      </div>
    </Modal>
  )
}

const scopeHint: Record<string, string> = {
  client: 'SDK 和客户端拉取配置用，能读到敏感值。',
  'openapi:read': '脚本、CI 和只读的 MCP 服务器用，敏感值打码。',
  'openapi:write': '脚本和 CI 用，可以改配置并直接发布。',
  alerts: '只能接收 Alertmanager 告警。',
  'mcp:draft': '给 AI 助手（MCP 服务器加 --drafts）用：只能读配置、改草稿、提交发布申请。发布一定要有人审批，不能审批、回滚、改灰度和标签，也看不到敏感值的明文。审计日志里记为 agent:令牌名。',
}
const scopeName: Record<string, string> = { client: '客户端读取配置', 'openapi:read': 'Open API 只读', 'openapi:write': 'Open API 读写与发布', alerts: '接收告警（指标门禁）', 'mcp:draft': 'AI Agent：改草稿、提交发布申请' }

function Tokens({ app, isOwner, info }: { app: string; isOwner: boolean; info?: App }) {
  const list = useLoad(() => get<Token[]>(`/api/apps/${enc(app)}/tokens`), [app])
  const envs = useLoad(() => get<Env[]>('/api/envs'), [])
  const [creating, setCreating] = useState(false)
  const [created, setCreated] = useState<Token | null>(null)
  const [f, setF] = useState({ name: '', scope: 'client', env: '' })
  const [revoking, setRevoking] = useState<Token | null>(null)
  const { busy, run } = useAction()
  const toast = useToast()
  return (
    <Card className="overflow-hidden">
      <SectionHead title="访问令牌" description="令牌只在创建时显示一次，服务端只保存它的哈希。"
        actions={isOwner && <Button onClick={() => setCreating(true)}><Icon name="key" />创建令牌</Button>} />
      {info && info.clientAuthEffective !== 'off' && list.data && !list.data.some(t => t.scope === 'client') && (
        <div className="px-6 pb-4"><Banner tone="amber" className="mb-0">
          这个应用的客户端鉴权是<b>{authModeName[info.clientAuthEffective]}</b>，但还没有 client 令牌。{info.clientAuthEffective === 'enforce' ? '客户端现在拉不到配置，' : ''}创建一个 client 令牌，配置到 SDK 的 token（或环境变量 DBOLLO_TOKEN）。
        </Banner></div>
      )}
      <div className="border-t">
        {list.data && !list.data.length ? <Empty icon="key" title="还没有访问令牌">客户端读取敏感配置、或应用开启了客户端鉴权时需要令牌；CI 等系统通过 Open API 管理配置也用它。</Empty> : (
          <Table>
            <TableHeader><TableRow className="hover:bg-transparent"><TableHead className="pl-6">名称</TableHead><TableHead>前缀</TableHead><TableHead>权限</TableHead><TableHead>环境</TableHead><TableHead>最近使用</TableHead><TableHead className={isOwner ? '' : 'pr-6'}>创建</TableHead>{isOwner && <TableHead className="w-px pr-6" />}</TableRow></TableHeader>
            <TableBody>{list.data?.map(t => (
              <TableRow key={t.id}>
                <TableCell className="pl-6 font-medium">{t.name}</TableCell>
                <TableCell className="font-mono text-[13px]">{t.prefix}…</TableCell>
                <TableCell><Tag tone="indigo">{scopeName[t.scope]}</Tag></TableCell>
                <TableCell className="font-mono text-[13px]">{t.env || <span className="font-sans text-muted-foreground">全部</span>}</TableCell>
                <TableCell className="whitespace-nowrap text-muted-foreground">{t.lastUsedAt ? timeAgo(t.lastUsedAt) : '从未'}</TableCell>
                <TableCell className={isOwner ? 'whitespace-nowrap text-muted-foreground' : 'whitespace-nowrap pr-6 text-muted-foreground'}>{t.createdBy} · {fmtTime(t.createdAt)}</TableCell>
                {isOwner && <TableCell className="w-px whitespace-nowrap pr-6 text-right"><Button variant="ghost-destructive" size="sm" onClick={() => setRevoking(t)}>吊销</Button></TableCell>}
              </TableRow>))}</TableBody>
          </Table>
        )}
      </div>
      {creating && <Modal title="创建访问令牌" onClose={() => setCreating(false)} footer={<><Button variant="outline" onClick={() => setCreating(false)}>取消</Button>
        <Button disabled={busy || !f.name} onClick={() => run(() => post<Token>(`/api/apps/${enc(app)}/tokens`, f)).then(t => { setCreating(false); setCreated(t!); setF({ name: '', scope: 'client', env: '' }); list.reload() }).catch(() => {})}>创建</Button></>}>
        <Field label="名称"><Input autoFocus placeholder="order-service 生产实例" value={f.name} onChange={e => setF({ ...f, name: e.target.value })} /></Field>
        <Field label="权限" hint={scopeHint[f.scope]}><NativeSelect value={f.scope} onChange={e => setF({ ...f, scope: e.target.value })}>{Object.entries(scopeName).map(([k, v]) => <option key={k} value={k}>{v}</option>)}</NativeSelect></Field>
        <Field label="限定环境" hint="建议生产令牌只授权 PRO，测试环境泄露的令牌拿不到生产配置。" className="mb-0"><NativeSelect value={f.env} onChange={e => setF({ ...f, env: e.target.value })}><option value="">所有环境</option>{envs.data?.map(e => <option key={e.name} value={e.name}>{e.name}</option>)}</NativeSelect></Field>
      </Modal>}
      {created && <Modal title="令牌已创建" onClose={() => setCreated(null)} footer={<Button onClick={() => setCreated(null)}>我已保存</Button>}>
        <Banner tone="amber">这是唯一一次显示完整令牌，请立即复制保存。</Banner>
        <div className="flex items-center gap-2">
          <Input readOnly value={created.token} className="select-all font-mono text-[13px]" onFocus={e => e.currentTarget.select()} />
          <Button variant="outline" className="shrink-0" onClick={() => copy(created.token!, toast)}><Icon name="copy" />复制</Button>
        </div>
      </Modal>}
      {revoking && <Confirm title={`吊销令牌 ${revoking.name}？`} danger okText="吊销" body="使用这个令牌的客户端和系统会立刻失去访问权限。" onOk={() => run(() => del(`/api/apps/${enc(app)}/tokens/${revoking.id}`), '令牌已吊销').then(list.reload)} onClose={() => setRevoking(null)} />}
    </Card>
  )
}

const inlineCode = 'rounded bg-muted px-1 py-0.5 font-mono text-[12px] text-foreground'

function Webhooks({ app, isOwner }: { app: string; isOwner: boolean }) {
  const list = useLoad(() => get<Webhook[]>(`/api/apps/${enc(app)}/webhooks`), [app])
  const [url, setUrl] = useState('')
  const [secret, setSecret] = useState('')
  const { busy, run } = useAction()
  const toast = useToast()
  return (
    <div className="space-y-6">
      <Card className="overflow-hidden">
        <SectionHead title="Webhook" description={<>每次发布、灰度、回滚后，Dbollo 会向这些地址 POST 一条 JSON，并用 HMAC-SHA256 签名放在 <code className={inlineCode}>X-Dbollo-Signature</code> 头里，收不到 2xx 会在 1 秒到 30 分钟之间逐级重试，最多投递 7 次，每次带同一个 <code className={inlineCode}>X-Dbollo-Delivery</code>。可以对接钉钉、飞书机器人的中转服务或 CI。</>} />
        {isOwner && <div className="flex items-center gap-2 border-t bg-muted/30 px-6 py-4">
          <Input className="font-mono" placeholder="https://hooks.example.com/dbollo" value={url} onChange={e => setUrl(e.target.value)} />
          <Button className="shrink-0" disabled={!url || busy} onClick={() => run(() => post<Webhook>(`/api/apps/${enc(app)}/webhooks`, { url }), 'Webhook 已添加').then(w => { setUrl(''); setSecret(w?.secret || ''); list.reload() }).catch(() => {})}><Icon name="plus" />添加</Button>
        </div>}
        {secret && <div className="border-t px-6 py-4">
          <Banner tone="amber" className="mb-0" actions={<Button variant="outline" size="sm" onClick={() => copy(secret, toast)}><Icon name="copy" />复制</Button>}>
            签名密钥（只显示一次）：<code className="select-all break-all font-mono text-[12.5px]">{secret}</code>
          </Banner>
        </div>}
        <div className="border-t">
          {list.data && !list.data.length ? <Empty icon="hook" title="还没有 Webhook" /> : (
            <Table>
              <TableHeader><TableRow className="hover:bg-transparent"><TableHead className="pl-6">地址</TableHead><TableHead>最近一次投递</TableHead><TableHead className={isOwner ? '' : 'pr-6'}>创建</TableHead>{isOwner && <TableHead className="w-px pr-6" />}</TableRow></TableHeader>
              <TableBody>{list.data?.map(w => (
                <TableRow key={w.id}>
                  <TableCell className="break-all pl-6 font-mono text-[13px]">{w.url}</TableCell>
                  <TableCell>{(b => b ? <Tag tone={b.tone} title={w.lastStatus}>{b.text}</Tag> : <span className="text-muted-foreground">尚未触发</span>)(lastStatusBadge(w.lastStatus))}</TableCell>
                  <TableCell className={isOwner ? 'whitespace-nowrap text-muted-foreground' : 'whitespace-nowrap pr-6 text-muted-foreground'}>{fmtTime(w.createdAt)}</TableCell>
                  {isOwner && <TableCell className="w-px whitespace-nowrap pr-6 text-right"><Button variant="ghost-destructive" size="sm" onClick={() => run(() => del(`/api/apps/${enc(app)}/webhooks/${w.id}`), '已删除').then(list.reload)}>删除</Button></TableCell>}
                </TableRow>))}</TableBody>
            </Table>
          )}
        </div>
      </Card>
      {list.data && list.data.length > 0 && <WebhookDeliveries app={app} hooks={list.data} isOwner={isOwner} />}
    </div>
  )
}

function Access({ app, info }: { app: string; info?: App }) {
  const [origin, setOrigin] = useState('')
  const auth = `-H "Authorization: Bearer $DBOLLO_TOKEN" `
  useEffect(() => setOrigin(window.location.origin), [])
  const toast = useToast()
  const blocks: [string, string][] = [
    ['Go SDK（实时推送 + 本地缓存兜底）', `// go get github.com/Chenfyuan/dbollo/server/sdk/dbollo
client, err := dbollo.New(dbollo.Options{
    Server:     "${origin}",
    App:        "${app}",
    Env:        "PRO",
    Namespaces: []string{"application"},
    Token:      os.Getenv("DBOLLO_TOKEN"), // client 令牌：应用开启客户端鉴权、或读取敏感配置时需要
    CacheDir:   "/var/cache/dbollo",
})
port := client.Get("application", "server.port")
client.OnChange(func(e dbollo.ChangeEvent) { log.Println("配置已更新", e.Changes) })`],
    ['HTTP 拉取（任何语言）', `export DBOLLO_TOKEN=dbk_...   # 「访问令牌」页创建的 client 令牌
curl -s ${auth}${origin}/v1/configs/${app}/PRO/default/application
# 直接拿 properties / json / yaml 原文
curl -s ${auth}${origin}/v1/configs/${app}/PRO/default/application/raw`],
    ['订阅变更：SSE（推荐）', `curl -N ${auth}"${origin}/v1/watch?app=${app}&env=PRO&ns=application:0"
# 每次发布都会收到一条 event: change`],
    ['订阅变更：长轮询（兼容 Apollo 风格客户端）', `curl -s ${auth}"${origin}/v1/notifications?app=${app}&env=PRO&ns=application:<当前 releaseId>&timeout=60"
# 有变化立即返回 200，60 秒无变化返回 304`],
    ['Open API（CI 改配置并发布）', `TOKEN=dbk_...   # 权限选「Open API 读写与发布」
curl -X PUT -H "Authorization: Bearer $TOKEN" -d '{"value":"200"}' \\
  ${origin}/api/apps/${app}/envs/FAT/clusters/default/namespaces/application/items/pool.size
curl -X POST -H "Authorization: Bearer $TOKEN" -d '{"title":"CI 自动发布"}' \\
  ${origin}/api/apps/${app}/envs/FAT/clusters/default/namespaces/application/publish`],
  ]
  return (
    <Card>
      <SectionHead title="接入指南" description={<>用 SDK、HTTP 或 Open API 接入这个应用的配置。{info && <> 客户端鉴权：<b>{authModeName[info.clientAuthEffective]}</b>{info.clientAuthEffective === 'enforce' ? '，客户端必须带 client 令牌。' : info.clientAuthEffective === 'warn' ? '，不带令牌也能拉取，但会被标出。' : '。'}</>}</>} />
      <CardContent className="space-y-6">
        {blocks.map(([t, c]) => (
          <section key={t}>
            <div className="mb-2 flex items-center gap-2">
              <h3 className="text-sm font-semibold">{t}</h3>
              <Button variant="ghost" size="sm" className="-mr-2 ml-auto text-muted-foreground" onClick={() => copy(c, toast)}><Icon name="copy" size={13} />复制</Button>
            </div>
            <CodeBlock>{c}</CodeBlock>
          </section>
        ))}
      </CardContent>
    </Card>
  )
}
