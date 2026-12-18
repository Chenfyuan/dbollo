import { useEffect, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { get, SearchHit } from '../api'
import { Topbar } from '../App'
import { Empty, useLoad } from '../ui'

export default function Search() {
  const [sp, setSp] = useSearchParams()
  const q = sp.get('q') || ''
  const [text, setText] = useState(q)
  useEffect(() => setText(q), [q])
  const hits = useLoad(() => (q.length >= 2 ? get<SearchHit[]>('/api/search?q=' + encodeURIComponent(q)) : Promise.resolve(null)), [q])
  const mark = (s: string) => {
    const i = s.toLowerCase().indexOf(q.toLowerCase())
    return i < 0 ? s : <>{s.slice(0, i)}<mark style={{ background: '#fef08a', padding: 0 }}>{s.slice(i, i + q.length)}</mark>{s.slice(i + q.length)}</>
  }
  return (
    <>
      <Topbar><b>全局搜索</b></Topbar>
      <div className="content">
        <div className="page-head"><div><h1>全局搜索</h1><p>在你有权限的所有应用、环境和集群里查找配置 key 或值。敏感配置只按 key 匹配，值不会出现在结果里。</p></div></div>
        <form className="row" style={{ marginBottom: 16, maxWidth: 560 }} onSubmit={e => { e.preventDefault(); setSp({ q: text.trim() }) }}>
          <input className="input" autoFocus placeholder="例如 jdbc:mysql 或 timeout" value={text} onChange={e => setText(e.target.value)} />
          <button className="btn primary">搜索</button>
        </form>
        {hits.error && <div className="banner red">{hits.error}</div>}
        {hits.data && (
          <div className="card">
            {!hits.data.length ? <Empty icon="🔍" title={`没有找到「${q}」`} /> : (
              <table className="tbl">
                <thead><tr><th>位置</th><th>Key</th><th>Value</th></tr></thead>
                <tbody>{hits.data.map((h, i) => (
                  <tr key={i}>
                    <td style={{ whiteSpace: 'nowrap' }}><Link to={`/apps/${h.scope.app}?env=${h.scope.env}&cluster=${h.scope.cluster}&ns=${h.scope.namespace}`} className="mono" style={{ fontSize: 13 }}>{h.scope.app}</Link><div className="faint mono" style={{ fontSize: 12 }}>{h.scope.env} / {h.scope.cluster} / {h.scope.namespace}</div></td>
                    <td className="key">{mark(h.key)}</td>
                    <td className="val">{h.secret ? <span className="secret-val">•••••• 🔒</span> : mark(h.value)}</td>
                  </tr>))}</tbody>
              </table>
            )}
          </div>
        )}
      </div>
    </>
  )
}
