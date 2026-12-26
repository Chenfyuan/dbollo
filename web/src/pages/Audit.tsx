import { useState } from 'react'
import { Link } from 'react-router-dom'
import { App, AuditEntry, get } from '../api'
import { Topbar } from '../App'
import { Content, Empty, fmtTime, PageHeader, Tag, useLoad } from '../ui'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { NativeSelect } from '@/components/ui/native-select'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'

const names: Record<string, string> = {
  'app.create': '创建了应用', 'app.update': '修改了应用', 'app.delete': '删除了应用', 'cluster.create': '创建了集群',
  'namespace.create': '创建了命名空间', 'namespace.update': '修改了命名空间设置', 'namespace.delete': '删除了命名空间',
  'item.set': '修改了配置', 'item.delete': '删除了配置', 'item.text': '以文本方式编辑了配置', 'item.replace': '整体替换了配置（导入）', 'item.reveal': '查看了敏感配置',
  'draft.discard': '放弃了草稿', 'draft.sync': '同步了配置到', 'release.publish': '发布了', 'release.gray': '灰度发布了',
  'release.rollback': '回滚了', 'release.promote': '全量了灰度', 'gray.rules': '调整了灰度规则', 'gray.promote': '全量了灰度', 'gray.abort': '撤销了灰度',
  'request.open': '提交了发布申请', 'request.approve': '批准了发布申请', 'request.rejected': '驳回了发布申请', 'request.closed': '撤回了发布申请', 'request.stale': '发布申请已失效',
  'member.set': '设置了成员权限', 'member.remove': '移除了成员', 'token.create': '创建了访问令牌', 'token.delete': '删除了访问令牌',
  'webhook.create': '添加了 Webhook', 'webhook.delete': '删除了 Webhook', 'webhook.retry': '手动重试了 Webhook 投递', 'user.create': '创建了用户', 'user.password': '修改了密码', 'env.create': '创建了环境',
  'namespace.link': '关联了公共命名空间', 'namespace.unlink': '取消关联了公共命名空间', 'policy.windows': '设置了发布窗口',
  'freeze.create': '创建了变更冻结', 'freeze.cancel': '取消了变更冻结', 'release.emergency': '紧急发布了', 'release.tag': '移动了版本标签', 'release.untag': '删除了版本标签', 'secret.expiry': '设置了到期时间', 'secret.expiring': '提醒即将到期', 'secret.expired': '提醒已经到期',
  'schedule.create': '创建了定时发布', 'schedule.cancel': '取消了定时发布',
}
export const actionText = (a: string) => names[a] || a

export default function Audit() {
  const apps = useLoad(() => get<App[]>('/api/apps'), [])
  const [app, setApp] = useState('')
  const [pages, setPages] = useState<AuditEntry[][]>([])
  const first = useLoad(() => get<AuditEntry[]>('/api/audit?limit=50' + (app ? '&app=' + app : '')), [app])
  const all = [...(first.data || []), ...pages.flat()]
  const more = async () => {
    const last = all[all.length - 1]
    if (!last) return
    const next = await get<AuditEntry[]>(`/api/audit?limit=50&before=${last.id}` + (app ? '&app=' + app : ''))
    setPages(p => [...p, next])
  }
  const lastPage = pages.length ? pages[pages.length - 1] : first.data
  return (
    <>
      <Topbar><b>审计日志</b></Topbar>
      <Content>
        <PageHeader title="审计日志" description="每一次修改、发布、审批和查看敏感配置都会留下记录，不可修改。"
          actions={<NativeSelect wrapperClassName="w-56" value={app} onChange={e => { setApp(e.target.value); setPages([]) }}>
            <option value="">全部应用</option>{apps.data?.map(a => <option key={a.id} value={a.id}>{a.name || a.id}</option>)}</NativeSelect>} />
        <Card>
          {first.data && !all.length ? <Empty icon="log" title="暂无记录" /> : (
            <Table>
              <TableHeader><TableRow><TableHead className="w-40">时间</TableHead><TableHead className="w-28">操作人</TableHead><TableHead>操作</TableHead><TableHead>位置</TableHead><TableHead>详情</TableHead></TableRow></TableHeader>
              <TableBody>{all.map(r => (
                <TableRow key={r.id}>
                  <TableCell className="whitespace-nowrap text-[13px] tabular-nums text-muted-foreground">{fmtTime(r.ts)}</TableCell>
                  <TableCell className="font-medium">{r.actor.startsWith('agent:') ? <><Tag tone="indigo" className="mr-1.5">Agent</Tag>{r.actor.slice(6)}</> : r.actor}</TableCell>
                  <TableCell>{actionText(r.action)}</TableCell>
                  <TableCell className="font-mono text-[12.5px]">{r.app && <Link to={`/apps/${r.app}`} className="font-medium hover:underline">{r.app}</Link>}{r.env && <span className="text-muted-foreground"> / {[r.env, r.cluster, r.namespace].filter(Boolean).join(' / ')}</span>}</TableCell>
                  <TableCell className="max-w-[360px] break-all font-mono text-xs text-muted-foreground">{detail(r.detail)}</TableCell>
                </TableRow>))}</TableBody>
            </Table>
          )}
          {lastPage && lastPage.length === 50 && <div className="flex justify-center border-t p-4"><Button variant="outline" onClick={more}>加载更多</Button></div>}
        </Card>
      </Content>
    </>
  )
}

function detail(d: any): string {
  if (!d || typeof d !== 'object') return ''
  return Object.entries(d).filter(([, v]) => v !== '' && v !== null && v !== undefined && !(Array.isArray(v) && !v.length)).map(([k, v]) => `${k}=${typeof v === 'object' ? JSON.stringify(v) : v}`).join('  ').slice(0, 240)
}
