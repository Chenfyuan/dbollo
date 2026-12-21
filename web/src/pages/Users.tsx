import { useState } from 'react'
import { ApiError, del, enc, Env, get, post, put, User } from '../api'
import { Topbar, useSession } from '../App'
import { Avatar, Banner, Confirm, Content, copy, Field, fmtTime, Icon, Modal, PageHeader, Tag, timeAgo, useAction, useLoad, useToast } from '../ui'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'

/** The state badges shown for an account, most important first. */
export function userStatus(u: User): [string, string][] {
  const out: [string, string][] = []
  if (u.disabled) out.push(['已停用', 'red'])
  if (u.locked) out.push(['已锁定', 'amber'])
  if (u.mustChangePassword) out.push(['待改密码', 'blue'])
  if (!out.length) out.push(['正常', 'green'])
  return out
}

type Dialog =
  | { kind: 'reset'; user: User }
  | { kind: 'delete'; user: User }
  | { kind: 'disable'; user: User }
  | { kind: 'password'; user: string; password: string; created?: boolean }

export default function Users() {
  const users = useLoad(() => get<User[]>('/api/users'), [])
  const envs = useLoad(() => get<Env[]>('/api/envs'), [])
  const [newUser, setNewUser] = useState(false)
  const [newEnv, setNewEnv] = useState(false)
  const [editEnv, setEditEnv] = useState<Env | null>(null)
  const [dialog, setDialog] = useState<Dialog | null>(null)
  const { me } = useSession()
  const { run } = useAction()
  const act = (path: string, ok: string) => run(() => post(path), ok).then(users.reload).catch(() => {})
  return (
    <>
      <Topbar><b>用户与环境</b></Topbar>
      <Content>
        <PageHeader title="用户与环境" description="管理员可以添加、停用、删除用户，重置密码，创建环境。应用内的权限在各应用的「成员与权限」里分配。" />
        <div className="grid items-start gap-6 xl:grid-cols-[minmax(0,1.6fr)_minmax(0,1fr)]">
          <Card className="overflow-hidden">
            <div className="flex items-center gap-3 border-b px-5 py-3.5"><h3 className="font-semibold">用户</h3><span className="text-sm text-muted-foreground">{users.data?.length ?? ''}</span>
              <Button size="sm" className="ml-auto" onClick={() => setNewUser(true)}><Icon name="plus" />添加用户</Button></div>
            <Table>
              <TableHeader><TableRow className="hover:bg-transparent"><TableHead className="pl-5">用户</TableHead><TableHead className="hidden sm:table-cell">角色</TableHead><TableHead>状态</TableHead><TableHead className="hidden md:table-cell">最近登录</TableHead><TableHead className="w-px pr-5" /></TableRow></TableHeader>
              <TableBody>{users.data?.map(u => (
                <TableRow key={u.username} className={u.disabled ? 'text-muted-foreground' : ''}>
                  <TableCell className="pl-5"><div className="flex items-center gap-3"><Avatar name={u.display || u.username} className={u.disabled ? 'opacity-50' : ''} /><div className="min-w-0"><div className="font-medium">{u.display || u.username}{u.username === me.user && <span className="ml-1 font-normal text-muted-foreground">（你）</span>}</div><div className="font-mono text-xs text-muted-foreground">{u.username}</div></div></div></TableCell>
                  <TableCell className="hidden align-middle sm:table-cell"><div className="flex flex-wrap gap-1.5">{u.admin ? <Tag tone="indigo">管理员</Tag> : <Tag>成员</Tag>}{u.source && <Tag title="通过单点登录自动开通，密码由公司身份系统管理">单点登录 · {u.source}</Tag>}</div></TableCell>
                  <TableCell className="align-middle"><div className="flex flex-wrap gap-1">{userStatus(u).map(([l, t]) => <Tag key={l} tone={t} title={l === '已锁定' && u.lockedUntil ? `锁定到 ${fmtTime(u.lockedUntil)}` : undefined}>{l}</Tag>)}</div></TableCell>
                  <TableCell className="hidden whitespace-nowrap align-middle text-muted-foreground md:table-cell" title={u.lastLoginAt ? fmtTime(u.lastLoginAt) : undefined}>{u.lastLoginAt ? timeAgo(u.lastLoginAt) : '从未登录'}</TableCell>
                  <TableCell className="w-px pr-5 text-right align-middle">{u.username !== me.user && (
                    <DropdownMenu>
                      <DropdownMenuTrigger asChild><Button variant="ghost" size="sm" className="h-8 w-8 p-0" aria-label={`管理 ${u.username}`}><Icon name="more" /></Button></DropdownMenuTrigger>
                      <DropdownMenuContent align="end" className="w-44">
                        {!u.source && <DropdownMenuItem onSelect={() => setDialog({ kind: 'reset', user: u })}><Icon name="reset" />重置密码</DropdownMenuItem>}
                        {u.locked && <DropdownMenuItem onSelect={() => act(`/api/users/${enc(u.username)}/unlock`, '已解锁')}><Icon name="unlock" />解除锁定</DropdownMenuItem>}
                        {u.disabled
                          ? <DropdownMenuItem onSelect={() => act(`/api/users/${enc(u.username)}/enable`, '已启用')}><Icon name="enable" />启用</DropdownMenuItem>
                          : <DropdownMenuItem onSelect={() => setDialog({ kind: 'disable', user: u })}><Icon name="ban" />停用</DropdownMenuItem>}
                        <DropdownMenuSeparator />
                        <DropdownMenuItem className="text-destructive focus:text-destructive" onSelect={() => setDialog({ kind: 'delete', user: u })}><Icon name="trash" />删除</DropdownMenuItem>
                      </DropdownMenuContent>
                    </DropdownMenu>)}
                  </TableCell>
                </TableRow>))}</TableBody>
            </Table>
            <div className="border-t bg-muted/30 px-5 py-3 text-xs leading-relaxed text-muted-foreground">密码连续输错默认 5 次会临时锁定 15 分钟（可用 DBOLLO_LOGIN_MAX_FAILURES、DBOLLO_LOGIN_LOCK_MINUTES 调整），管理员可以提前解锁。</div>
          </Card>
          <Card className="overflow-hidden">
            <div className="flex items-center gap-3 border-b px-5 py-3.5"><h3 className="font-semibold">环境</h3>
              <Button size="sm" variant="outline" className="ml-auto" onClick={() => setNewEnv(true)}><Icon name="plus" />新建环境</Button></div>
            <div className="divide-y">{envs.data?.map(e => (
              <div key={e.name} className="flex items-center gap-4 px-5 py-3">
                <span className="w-16 font-mono text-sm font-semibold">{e.name}</span>
                <span className="min-w-0 flex-1 text-sm text-muted-foreground">{e.description}</span>
                {e.protected && <Tag tone="amber"><Icon name="lock" />受保护</Tag>}
                <Button variant="ghost" size="sm" className="h-8 w-8 p-0" aria-label={`编辑 ${e.name}`} onClick={() => setEditEnv(e)}><Icon name="edit" size={14} /></Button>
              </div>))}</div>
            <div className="border-t bg-muted/30 px-5 py-4 text-xs leading-relaxed text-muted-foreground">所有环境由同一个 Dbollo 实例管理。受保护环境里，应用的编辑者只能查看，只有负责人和在「成员与权限」里被单独授权的成员能修改和发布。</div>
          </Card>
        </div>
      </Content>
      {newUser && <NewUser onClose={() => setNewUser(false)} onDone={(name, pw) => { users.reload(); if (pw) setDialog({ kind: 'password', user: name, password: pw, created: true }) }} />}
      {newEnv && <EnvDialog onClose={() => setNewEnv(false)} onDone={envs.reload} />}
      {editEnv && <EnvDialog env={editEnv} onClose={() => setEditEnv(null)} onDone={envs.reload} />}
      {dialog?.kind === 'reset' && <ResetPassword user={dialog.user} onClose={() => setDialog(null)} onDone={pw => { users.reload(); setDialog(pw ? { kind: 'password', user: dialog.user.username, password: pw } : null) }} />}
      {dialog?.kind === 'password' && <ShowPassword {...dialog} onClose={() => setDialog(null)} />}
      {dialog?.kind === 'disable' && <Confirm title={`停用 ${dialog.user.display || dialog.user.username}？`} danger okText="停用"
        body={<>停用后对方立即退出所有登录，也不能再登录。应用成员关系和环境权限会保留，重新启用即可恢复。Open API 令牌属于应用，不受影响。</>}
        onOk={() => run(() => post(`/api/users/${enc(dialog.user.username)}/disable`), '已停用').then(users.reload)} onClose={() => setDialog(null)} />}
      {dialog?.kind === 'delete' && <Confirm title={`删除 ${dialog.user.display || dialog.user.username}？`} danger okText="删除"
        body={<div className="space-y-2">
          <p>删除后对方立即退出登录，移出所有应用，不能恢复。</p>
          <p>审计日志、发布记录和审批记录里仍会显示 <span className="font-mono text-foreground">{dialog.user.username}</span>，这个用户名也不能再分配给别人。只是暂时不让登录的话，用「停用」就好。</p>
          <p>如果对方是某个应用唯一的负责人，需要先给那个应用指定新的负责人。</p>
        </div>}
        onOk={() => run(() => del(`/api/users/${enc(dialog.user.username)}`), '用户已删除').then(users.reload)} onClose={() => setDialog(null)} />}
    </>
  )
}

function NewUser({ onClose, onDone }: { onClose: () => void; onDone: (name: string, generated?: string) => void }) {
  const [f, setF] = useState({ username: '', display: '', password: '', admin: false, mustChangePassword: true })
  const [err, setErr] = useState('')
  const { busy, run } = useAction()
  const ok = f.username && (!f.password || f.password.length >= 8)
  return (
    <Modal title="添加用户" onClose={onClose} footer={<><Button variant="outline" onClick={onClose}>取消</Button>
      <Button disabled={busy || !ok} onClick={() => run(() => post<{ password?: string }>('/api/users', f), '用户已创建').then(r => { onDone(f.username, r?.password); onClose() }).catch(e => e instanceof ApiError && setErr(e.message))}>创建</Button></>}>
      <Field label="用户名"><Input className="font-mono" autoFocus value={f.username} onChange={e => setF({ ...f, username: e.target.value.trim() })} /></Field>
      <Field label="显示名"><Input value={f.display} onChange={e => setF({ ...f, display: e.target.value })} /></Field>
      <Field label="初始密码" hint="留空会自动生成一个，创建后只显示一次。自己设置的话至少 8 位。"><Input type="password" autoComplete="new-password" placeholder="自动生成" value={f.password} onChange={e => setF({ ...f, password: e.target.value })} /></Field>
      <div className="grid gap-3">
        <label className="flex cursor-pointer items-center gap-2 text-sm"><Checkbox checked={f.mustChangePassword || !f.password} disabled={!f.password} onCheckedChange={v => setF({ ...f, mustChangePassword: v === true })} />首次登录时必须修改密码</label>
        <label className="flex cursor-pointer items-center gap-2 text-sm"><Checkbox checked={f.admin} onCheckedChange={v => setF({ ...f, admin: v === true })} />设为管理员（可访问所有应用）</label>
      </div>
      {err && <Banner tone="red" className="mb-0 mt-4">{err}</Banner>}
    </Modal>
  )
}

function ResetPassword({ user, onClose, onDone }: { user: User; onClose: () => void; onDone: (generated?: string) => void }) {
  const [manual, setManual] = useState(false)
  const [password, setPassword] = useState('')
  const [mustChange, setMustChange] = useState(true)
  const [err, setErr] = useState('')
  const { busy, run } = useAction()
  return (
    <Modal title={`重置 ${user.display || user.username} 的密码`} onClose={onClose} footer={<><Button variant="outline" onClick={onClose}>取消</Button>
      <Button disabled={busy || (manual && password.length < 8)} onClick={() => run(() => post<{ password?: string }>(`/api/users/${enc(user.username)}/reset-password`, { password: manual ? password : '', mustChangePassword: mustChange }), '密码已重置')
        .then(r => { onDone(r?.password); if (!r?.password) onClose() }).catch(e => e instanceof ApiError && setErr(e.message))}>重置密码</Button></>}>
      <div className="mb-4 grid gap-2">
        <label className="flex cursor-pointer items-center gap-2 text-sm"><input type="radio" className="accent-foreground" checked={!manual} onChange={() => setManual(false)} />自动生成一个随机密码</label>
        <label className="flex cursor-pointer items-center gap-2 text-sm"><input type="radio" className="accent-foreground" checked={manual} onChange={() => setManual(true)} />自己设置</label>
      </div>
      {manual && <Field label="新密码" hint="至少 8 位，不能和用户名相同。"><Input type="password" autoFocus autoComplete="new-password" value={password} onChange={e => setPassword(e.target.value)} /></Field>}
      <label className="flex cursor-pointer items-center gap-2 text-sm"><Checkbox checked={mustChange} onCheckedChange={v => setMustChange(v === true)} />下次登录时必须修改密码</label>
      <Banner tone="blue" className="mb-0 mt-4">对方已有的登录会全部退出{user.locked ? '，账号锁定也会解除' : ''}。</Banner>
      {err && <Banner tone="red" className="mb-0 mt-4">{err}</Banner>}
    </Modal>
  )
}

function ShowPassword({ user, password, created, onClose }: { user: string; password: string; created?: boolean; onClose: () => void }) {
  const toast = useToast()
  return (
    <Modal title={created ? `已创建 ${user}` : `${user} 的新密码`} onClose={onClose} footer={<Button onClick={onClose}>我已记下</Button>}>
      <p className="mb-3 leading-relaxed text-muted-foreground">这个密码只显示这一次，请通过安全的方式交给对方。对方第一次登录时需要改成自己的密码。</p>
      <div className="flex items-center gap-2 rounded-lg border bg-muted/40 px-3 py-2.5">
        <code className="min-w-0 flex-1 select-all break-all font-mono text-[15px] tracking-wide">{password}</code>
        <Button variant="outline" size="sm" onClick={() => copy(password, toast)}><Icon name="copy" />复制</Button>
      </div>
    </Modal>
  )
}

function EnvDialog({ env, onClose, onDone }: { env?: Env; onClose: () => void; onDone: () => void }) {
  const [f, setF] = useState(env ? { ...env } : { name: '', description: '', protected: false })
  const { busy, run } = useAction()
  const save = () => env ? put(`/api/envs/${enc(env.name)}`, f) : post('/api/envs', f)
  return (
    <Modal title={env ? `编辑环境 ${env.name}` : '新建环境'} onClose={onClose} footer={<><Button variant="outline" onClick={onClose}>取消</Button>
      <Button disabled={busy || !f.name} onClick={() => run(save, env ? '环境已更新' : '环境已创建').then(() => { onDone(); onClose() }).catch(() => {})}>{env ? '保存' : '创建'}</Button></>}>
      {!env && <Field label="名称"><Input className="font-mono" autoFocus placeholder="SIT" value={f.name} onChange={e => setF({ ...f, name: e.target.value.trim().toUpperCase() })} /></Field>}
      <Field label="描述"><Input autoFocus={!!env} value={f.description} onChange={e => setF({ ...f, description: e.target.value })} /></Field>
      <label className="flex cursor-pointer items-start gap-2 text-sm"><Checkbox className="mt-0.5" checked={f.protected} onCheckedChange={v => setF({ ...f, protected: v === true })} />
        <span>受保护环境<span className="mt-0.5 block text-xs leading-relaxed text-muted-foreground">应用的编辑者在这里只能查看，只有负责人和被单独授权的成员能修改草稿和发布。</span></span></label>
    </Modal>
  )
}
