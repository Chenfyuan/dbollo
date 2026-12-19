import { useState } from 'react'
import { Link } from 'react-router-dom'
import { App, AuditEntry, get } from '../api'
import { Topbar } from '../App'
import { Empty, fmtTime, useLoad } from '../ui'

const names: Record<string, string> = {
  'app.create': '创建了应用', 'app.update': '修改了应用', 'app.delete': '删除了应用', 'cluster.create': '创建了集群',
  'namespace.create': '创建了命名空间', 'namespace.update': '修改了命名空间设置', 'namespace.delete': '删除了命名空间',
  'item.set': '修改了配置', 'item.delete': '删除了配置', 'item.text': '以文本方式编辑了配置', 'item.replace': '整体替换了配置（导入）', 'item.reveal': '查看了敏感配置',
  'draft.discard': '放弃了草稿', 'draft.sync': '同步了配置到', 'release.publish': '发布了', 'release.gray': '灰度发布了',
  'release.rollback': '回滚了', 'release.promote': '全量了灰度', 'gray.rules': '调整了灰度规则', 'gray.promote': '全量了灰度', 'gray.abort': '撤销了灰度',
  'request.open': '提交了发布申请', 'request.approve': '批准了发布申请', 'request.rejected': '驳回了发布申请', 'request.closed': '撤回了发布申请', 'request.stale': '发布申请已失效',
  'member.set': '设置了成员权限', 'member.remove': '移除了成员', 'token.create': '创建了访问令牌', 'token.delete': '删除了访问令牌',
  'webhook.create': '添加了 Webhook', 'webhook.delete': '删除了 Webhook', 'webhook.retry': '手动重试了 Webhook 投递', 'user.create': '创建了用户', 'user.password': '修改了密码', 'env.create': '创建了环境',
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
      <div className="content">
        <div className="page-head"><div><h1>审计日志</h1><p>每一次修改、发布、审批和查看敏感配置都会留下记录，不可修改。</p></div>
          <div className="actions"><select className="select" style={{ width: 220 }} value={app} onChange={e => { setApp(e.target.value); setPages([]) }}>
            <option value="">全部应用</option>{apps.data?.map(a => <option key={a.id} value={a.id}>{a.name || a.id}</option>)}</select></div>
        </div>
        <div className="card">
          {first.data && !all.length ? <Empty icon="📜" title="暂无记录" /> : (
            <table className="tbl">
              <thead><tr><th style={{ width: 150 }}>时间</th><th style={{ width: 110 }}>操作人</th><th>操作</th><th>位置</th><th>详情</th></tr></thead>
              <tbody>{all.map(r => (
                <tr key={r.id}>
                  <td className="faint" style={{ fontSize: 13 }}>{fmtTime(r.ts)}</td>
                  <td>{r.actor}</td>
                  <td>{actionText(r.action)}</td>
                  <td className="mono" style={{ fontSize: 12.5 }}>{r.app && <Link to={`/apps/${r.app}`}>{r.app}</Link>}{r.env && <span className="faint"> / {[r.env, r.cluster, r.namespace].filter(Boolean).join(' / ')}</span>}</td>
                  <td className="mono faint" style={{ fontSize: 12, maxWidth: 360, wordBreak: 'break-all' }}>{detail(r.detail)}</td>
                </tr>))}</tbody>
            </table>
          )}
          {lastPage && lastPage.length === 50 && <div style={{ padding: 14, textAlign: 'center' }}><button className="btn" onClick={more}>加载更多</button></div>}
        </div>
      </div>
    </>
  )
}

function detail(d: any): string {
  if (!d || typeof d !== 'object') return ''
  return Object.entries(d).filter(([, v]) => v !== '' && v !== null && v !== undefined && !(Array.isArray(v) && !v.length)).map(([k, v]) => `${k}=${typeof v === 'object' ? JSON.stringify(v) : v}`).join('  ').slice(0, 240)
}
