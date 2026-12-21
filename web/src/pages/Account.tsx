import { useState } from 'react'
import { post } from '../api'
import { Topbar, useSession } from '../App'
import { Banner, Content, Field, Icon, KV, PageHeader, Tag, useAction } from '../ui'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'

export const MIN_PASSWORD = 8
export const MAX_PASSWORD_BYTES = 72
// the same list the server refuses; admin123 was the old default
export const WEAK_PASSWORDS = ['admin123', 'admin1234', 'password', 'password1', '12345678', '123456789', '1234567890', '11111111', '00000000', '88888888', 'qwertyui', 'qwerty123', 'abcd1234', '1qaz2wsx', 'abc12345']

/** The same rules the server checks, so the form can say what's wrong before submitting. */
export function passwordProblems(f: { old: string; next: string; confirm: string }, username: string): string[] {
  const out: string[] = []
  if (!f.old) out.push('请输入当前密码')
  if (!f.next) return [...out, '请输入新密码']
  if ([...f.next].length < MIN_PASSWORD) out.push(`新密码至少 ${MIN_PASSWORD} 位`)
  if (new TextEncoder().encode(f.next).length > MAX_PASSWORD_BYTES) out.push(`新密码最多 ${MAX_PASSWORD_BYTES} 个字节（约 24 个汉字）`)
  if (f.next !== f.next.trim()) out.push('新密码首尾不能有空格')
  if (f.next.toLowerCase() === username.toLowerCase()) out.push('新密码不能和用户名相同')
  if (WEAK_PASSWORDS.includes(f.next.toLowerCase())) out.push('这个密码太常见了，请换一个')
  if (f.old && f.next === f.old) out.push('新密码不能和当前密码相同')
  if (f.confirm !== f.next) out.push('两次输入的新密码不一致')
  return out
}

/** Change-password form, used on the account page and the forced first-sign-in screen. */
export function PasswordForm({ forced, onDone }: { forced?: boolean; onDone?: () => void }) {
  const { me } = useSession()
  const [f, setF] = useState({ old: '', next: '', confirm: '' })
  const [show, setShow] = useState(false)
  const [tried, setTried] = useState(false)
  const [serverErr, setServerErr] = useState('')
  const { busy, run } = useAction()
  const problems = passwordProblems(f, me.user)
  const submit = async () => {
    setTried(true)
    setServerErr('')
    if (problems.length) return
    try {
      await run(() => post('/api/me/password', { old: f.old, new: f.next }), forced ? '密码已设置' : '密码已修改，其他设备上的登录已退出')
      setF({ old: '', next: '', confirm: '' })
      setTried(false)
      onDone?.()
    } catch (e) { setServerErr(e instanceof Error ? e.message : String(e)) }
  }
  const set = (k: keyof typeof f) => (e: React.ChangeEvent<HTMLInputElement>) => { setF({ ...f, [k]: e.target.value }); setServerErr('') }
  const type = show ? 'text' : 'password'
  return (
    <form onSubmit={e => { e.preventDefault(); submit() }}>
      <input type="text" autoComplete="username" value={me.user} readOnly hidden />
      <Field label={forced ? '当前密码（管理员给你的或日志里的一次性密码）' : '当前密码'}><Input type={type} autoFocus={forced} autoComplete="current-password" value={f.old} onChange={set('old')} /></Field>
      <Field label="新密码"><Input type={type} autoComplete="new-password" value={f.next} onChange={set('next')} /></Field>
      <Field label="再输一次新密码"><Input type={type} autoComplete="new-password" value={f.confirm} onChange={set('confirm')} /></Field>
      {(tried && problems.length > 0 || serverErr) && <Banner tone="red">{serverErr || problems[0]}</Banner>}
      {!forced && <Banner tone="blue">改完后，你在其他浏览器和设备上的登录会全部退出，这里保持登录。Open API 访问令牌不受影响。</Banner>}
      <div className="flex items-center gap-2">
        <Button type="submit" disabled={busy}>{forced ? '设置新密码' : '修改密码'}</Button>
        <Button type="button" variant="ghost" size="sm" className="ml-auto" onClick={() => setShow(x => !x)}><Icon name="eye" />{show ? '隐藏' : '显示'}密码</Button>
      </div>
    </form>
  )
}

export default function Account() {
  const { me } = useSession()
  if (!me) return null
  return (
    <>
      <Topbar><b>账号设置</b></Topbar>
      <Content className="max-w-3xl">
        <PageHeader title="账号设置" description="你登录控制台用的账号。" />
        <Card>
          <CardHeader className="pb-4"><CardTitle className="flex items-center gap-2 text-base"><Icon name="users" />基本信息</CardTitle></CardHeader>
          <CardContent>
            <KV items={[
              ['用户名', <span className="font-mono">{me.user}</span>],
              ['显示名', me.display || <span className="text-muted-foreground">未设置</span>],
              ['角色', me.admin ? <Tag tone="indigo">管理员</Tag> : '普通用户'],
              ['登录方式', me.source ? <>单点登录 <span className="font-mono text-muted-foreground">{me.source}</span></> : 'Dbollo 账号密码'],
            ]} />
          </CardContent>
        </Card>
        {me.source ? (
          <Banner tone="blue" className="mt-6">这个账号通过单点登录进入，没有 Dbollo 密码。修改密码请到公司的身份系统；管理员身份和应用权限会在每次登录时按你所在的组同步。</Banner>
        ) : <Card className="mt-6">
          <CardHeader className="pb-4">
            <div className="space-y-1.5"><CardTitle className="flex items-center gap-2 text-base"><Icon name="key" />修改密码</CardTitle>
              <CardDescription>至少 {MIN_PASSWORD} 位，不能和用户名相同，不能是 admin123 这类常见密码，首尾不能有空格。</CardDescription></div>
          </CardHeader>
          <CardContent><PasswordForm /></CardContent>
        </Card>}
      </Content>
    </>
  )
}
