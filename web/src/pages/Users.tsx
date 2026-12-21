import { useState } from 'react'
import { ApiError, Env, get, post, User } from '../api'
import { Topbar } from '../App'
import { Avatar, Banner, Content, Field, fmtTime, Icon, Modal, PageHeader, Tag, useAction, useLoad } from '../ui'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'

export default function Users() {
  const users = useLoad(() => get<User[]>('/api/users'), [])
  const envs = useLoad(() => get<Env[]>('/api/envs'), [])
  const [newUser, setNewUser] = useState(false)
  const [newEnv, setNewEnv] = useState(false)
  return (
    <>
      <Topbar><b>用户与环境</b></Topbar>
      <Content>
        <PageHeader title="用户与环境" description="管理员可以添加用户、创建环境。应用内的权限在各应用的「成员与权限」里分配。" />
        <div className="grid items-start gap-6 xl:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]">
          <Card>
            <div className="flex items-center gap-3 border-b px-5 py-3.5"><h3 className="font-semibold">用户</h3><span className="text-sm text-muted-foreground">{users.data?.length ?? ''}</span>
              <Button size="sm" className="ml-auto" onClick={() => setNewUser(true)}><Icon name="plus" />添加用户</Button></div>
            <Table>
              <TableHeader><TableRow><TableHead>用户</TableHead><TableHead>角色</TableHead><TableHead>创建时间</TableHead></TableRow></TableHeader>
              <TableBody>{users.data?.map(u => (
                <TableRow key={u.username}>
                  <TableCell><div className="flex items-center gap-3"><Avatar name={u.display || u.username} /><div><div className="font-medium">{u.display || u.username}</div><div className="font-mono text-xs text-muted-foreground">{u.username}</div></div></div></TableCell>
                  <TableCell className="align-middle"><div className="flex flex-wrap gap-1.5">{u.admin ? <Tag tone="indigo">管理员</Tag> : <Tag>成员</Tag>}{u.source && <Tag title="通过单点登录自动开通，密码由公司身份系统管理">单点登录 · {u.source}</Tag>}</div></TableCell>
                  <TableCell className="align-middle text-muted-foreground">{fmtTime(u.createdAt)}</TableCell>
                </TableRow>))}</TableBody>
            </Table>
          </Card>
          <Card>
            <div className="flex items-center gap-3 border-b px-5 py-3.5"><h3 className="font-semibold">环境</h3>
              <Button size="sm" variant="outline" className="ml-auto" onClick={() => setNewEnv(true)}><Icon name="plus" />新建环境</Button></div>
            <div className="divide-y">{envs.data?.map(e => (
              <div key={e.name} className="flex items-center gap-4 px-5 py-3">
                <span className="w-16 font-mono text-sm font-semibold">{e.name}</span>
                <span className="min-w-0 flex-1 text-sm text-muted-foreground">{e.description}</span>
                {e.protected && <Tag tone="amber"><Icon name="lock" />受保护</Tag>}
              </div>))}</div>
            <div className="border-t bg-muted/30 px-5 py-4 text-xs leading-relaxed text-muted-foreground sm:rounded-b-xl">所有环境由同一个 Dbollo 实例管理，不需要像 Apollo 那样为每个环境单独部署 Config Service 和数据库。受保护环境在发布时会额外提醒。</div>
          </Card>
        </div>
      </Content>
      {newUser && <NewUser onClose={() => setNewUser(false)} onDone={users.reload} />}
      {newEnv && <NewEnv onClose={() => setNewEnv(false)} onDone={envs.reload} />}
    </>
  )
}

function NewUser({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const [f, setF] = useState({ username: '', display: '', password: '', admin: false })
  const [err, setErr] = useState('')
  const { busy, run } = useAction()
  return (
    <Modal title="添加用户" onClose={onClose} footer={<><Button variant="outline" onClick={onClose}>取消</Button>
      <Button disabled={busy || !f.username || f.password.length < 8} onClick={() => run(() => post('/api/users', f), '用户已创建').then(() => { onDone(); onClose() }).catch(e => e instanceof ApiError && setErr(e.message))}>创建</Button></>}>
      <Field label="用户名"><Input className="font-mono" autoFocus value={f.username} onChange={e => setF({ ...f, username: e.target.value.trim() })} /></Field>
      <Field label="显示名"><Input value={f.display} onChange={e => setF({ ...f, display: e.target.value })} /></Field>
      <Field label="初始密码" hint="至少 8 位，用户登录后可自行修改。"><Input type="password" value={f.password} onChange={e => setF({ ...f, password: e.target.value })} /></Field>
      <label className="flex cursor-pointer items-center gap-2 text-sm"><Checkbox checked={f.admin} onCheckedChange={v => setF({ ...f, admin: v === true })} />设为管理员（可访问所有应用）</label>
      {err && <Banner tone="red" className="mb-0 mt-4">{err}</Banner>}
    </Modal>
  )
}

function NewEnv({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const [f, setF] = useState({ name: '', description: '', protected: false })
  const { busy, run } = useAction()
  return (
    <Modal title="新建环境" onClose={onClose} footer={<><Button variant="outline" onClick={onClose}>取消</Button>
      <Button disabled={busy || !f.name} onClick={() => run(() => post('/api/envs', f), '环境已创建').then(() => { onDone(); onClose() }).catch(() => {})}>创建</Button></>}>
      <Field label="名称"><Input className="font-mono" autoFocus placeholder="SIT" value={f.name} onChange={e => setF({ ...f, name: e.target.value.trim().toUpperCase() })} /></Field>
      <Field label="描述"><Input value={f.description} onChange={e => setF({ ...f, description: e.target.value })} /></Field>
      <label className="flex cursor-pointer items-center gap-2 text-sm"><Checkbox checked={f.protected} onCheckedChange={v => setF({ ...f, protected: v === true })} />受保护环境（发布时额外提醒）</label>
    </Modal>
  )
}
