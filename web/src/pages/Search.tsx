import { useEffect, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { get, SearchHit } from '../api'
import { Topbar } from '../App'
import { Banner, Content, Empty, Icon, PageHeader, useLoad } from '../ui'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'

export default function Search() {
  const [sp, setSp] = useSearchParams()
  const q = sp.get('q') || ''
  const [text, setText] = useState(q)
  useEffect(() => setText(q), [q])
  const hits = useLoad(() => (q.length >= 2 ? get<SearchHit[]>('/api/search?q=' + encodeURIComponent(q)) : Promise.resolve(null)), [q])
  const mark = (s: string) => {
    const i = s.toLowerCase().indexOf(q.toLowerCase())
    return i < 0 ? s : <>{s.slice(0, i)}<mark>{s.slice(i, i + q.length)}</mark>{s.slice(i + q.length)}</>
  }
  return (
    <>
      <Topbar><b>全局搜索</b></Topbar>
      <Content>
        <PageHeader title="全局搜索" description="在你有权限的所有应用、环境和集群里查找配置 key 或值。敏感配置只按 key 匹配，值不会出现在结果里。" />
        <form className="mb-6 flex max-w-xl gap-2" onSubmit={e => { e.preventDefault(); setSp({ q: text.trim() }) }}>
          <div className="relative flex-1">
            <Icon name="search" size={15} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted-foreground" />
            <Input className="h-10 pl-9" autoFocus placeholder="例如 jdbc:mysql 或 timeout" value={text} onChange={e => setText(e.target.value)} />
          </div>
          <Button className="h-10 px-5">搜索</Button>
        </form>
        {hits.error && <Banner tone="red">{hits.error}</Banner>}
        {hits.data && (
          <Card>
            {!hits.data.length ? <Empty icon="search" title={`没有找到「${q}」`} /> : (
              <>
                <div className="border-b px-5 py-3 text-sm text-muted-foreground">找到 <span className="font-medium text-foreground">{hits.data.length}</span> 条结果</div>
                <Table>
                  <TableHeader><TableRow><TableHead>位置</TableHead><TableHead>Key</TableHead><TableHead>Value</TableHead></TableRow></TableHeader>
                  <TableBody>{hits.data.map((h, i) => (
                    <TableRow key={i}>
                      <TableCell className="whitespace-nowrap">
                        <Link to={`/apps/${h.scope.app}?env=${h.scope.env}&cluster=${h.scope.cluster}&ns=${h.scope.namespace}`} className="font-mono text-[13px] font-medium hover:underline">{h.scope.app}</Link>
                        <div className="mt-0.5 font-mono text-xs text-muted-foreground">{h.scope.env} / {h.scope.cluster} / {h.scope.namespace}</div>
                      </TableCell>
                      <TableCell className="break-all font-mono text-[13px] font-medium">{mark(h.key)}</TableCell>
                      <TableCell className="max-w-[520px] whitespace-pre-wrap break-all font-mono text-[13px] text-muted-foreground">{h.secret ? <span className="inline-flex items-center gap-1.5 tracking-widest text-muted-foreground/70">••••••<Icon name="lock" size={12} /></span> : mark(h.value)}</TableCell>
                    </TableRow>))}</TableBody>
                </Table>
              </>
            )}
          </Card>
        )}
      </Content>
    </>
  )
}
