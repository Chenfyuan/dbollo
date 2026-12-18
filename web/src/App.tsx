import { createContext, useContext, useEffect, useState } from 'react'
import { Link, Navigate, NavLink, Route, Routes, useLocation, useNavigate } from 'react-router-dom'
import { get, Me, post, setUnauthorizedHandler } from './api'
import { Icon, Logo } from './ui'
import Login from './pages/Login'
import Dashboard from './pages/Dashboard'
import AppPage from './pages/AppPage'
import AppSettings from './pages/AppSettings'
import Requests from './pages/Requests'
import Compare from './pages/Compare'
import Search from './pages/Search'
import Audit from './pages/Audit'
import Users from './pages/Users'
import Account from './pages/Account'
import ReleaseControls from './pages/ReleaseControls'

interface Session { me: Me; setMe: (m: Me | null) => void; openRequests: number; refreshCounts: () => void }
const SessionCtx = createContext<Session>(null as any)
export const useSession = () => useContext(SessionCtx)

export default function App() {
  const [me, setMe] = useState<Me | null | undefined>(undefined)
  const [openRequests, setOpen] = useState(0)
  const nav = useNavigate()
  const loc = useLocation()

  useEffect(() => {
    setUnauthorizedHandler(() => { setMe(null) })
    get<Me>('/api/me').then(setMe).catch(() => setMe(null))
  }, [])
  const refreshCounts = () => { get('/api/requests?status=open').then((r: any[]) => setOpen(r.filter(x => x.canReview).length)).catch(() => {}) }
  useEffect(() => { if (me) refreshCounts() }, [me, loc.pathname])

  if (me === undefined) return null
  if (me === null) {
    return (
      <Routes>
        <Route path="/login" element={<Login onLogin={m => { setMe(m); nav(new URLSearchParams(loc.search).get('next') || '/') }} />} />
        <Route path="*" element={<Navigate to={'/login' + (loc.pathname !== '/' && loc.pathname !== '/login' ? '?next=' + encodeURIComponent(loc.pathname + loc.search) : '')} replace />} />
      </Routes>
    )
  }
  return (
    <SessionCtx.Provider value={{ me, setMe, openRequests, refreshCounts }}>
      <div className="shell">
        <aside className="side">
          <div className="brand">
            <Logo size={30} />
            <div>Dbollo<small>大菠萝配置中心</small></div>
          </div>
          <nav className="nav">
            <NavLink to="/" end><Icon name="home" />概览</NavLink>
            <NavLink to="/apps"><Icon name="apps" />应用</NavLink>
            <NavLink to="/requests"><Icon name="check" />发布审批{openRequests > 0 && <span className="count">{openRequests}</span>}</NavLink>
            <NavLink to="/controls"><Icon name="lock" />发布管控</NavLink>
            <NavLink to="/compare"><Icon name="compare" />环境对比</NavLink>
            <NavLink to="/search"><Icon name="search" />全局搜索</NavLink>
            <NavLink to="/audit"><Icon name="log" />审计日志</NavLink>
            {me.admin && <NavLink to="/users"><Icon name="users" />用户与环境</NavLink>}
          </nav>
          <div className="foot">
            <div className="avatar">{(me.display || me.user).slice(0, 1).toUpperCase()}</div>
            <div className="grow"><div style={{ color: '#fff' }}>{me.display || me.user}</div><div style={{ color: '#64748b', fontSize: 11.5 }}>{me.admin ? '管理员' : me.user}</div></div>
            <NavLink to="/account" className="btn ghost icon" style={{ color: '#94a3b8' }} title="账号设置 · 修改密码"><Icon name="key" /></NavLink>
            <button className="btn ghost icon" style={{ color: '#94a3b8' }} title="退出登录" onClick={async () => { await post('/api/logout'); setMe(null) }}><Icon name="logout" /></button>
          </div>
        </aside>
        <main className="main">
          <Routes>
            <Route path="/" element={<Dashboard />} />
            <Route path="/apps" element={<Dashboard appsOnly />} />
            <Route path="/apps/:app" element={<AppPage />} />
            <Route path="/apps/:app/settings" element={<AppSettings />} />
            <Route path="/requests" element={<Requests />} />
            <Route path="/controls" element={<ReleaseControls />} />
            <Route path="/compare" element={<Compare />} />
            <Route path="/search" element={<Search />} />
            <Route path="/audit" element={<Audit />} />
            <Route path="/account" element={<Account />} />
            <Route path="/users" element={me.admin ? <Users /> : <Navigate to="/" />} />
            <Route path="/login" element={<Navigate to="/" />} />
            <Route path="*" element={<div className="content"><h1>页面不存在</h1><p><Link to="/">返回概览</Link></p></div>} />
          </Routes>
        </main>
      </div>
    </SessionCtx.Provider>
  )
}

export function Topbar({ children }: { children?: React.ReactNode }) {
  const nav = useNavigate()
  const [q, setQ] = useState('')
  return (
    <div className="topbar">
      <div className="crumbs">{children}</div>
      <form className="searchbox" onSubmit={e => { e.preventDefault(); if (q.trim()) nav('/search?q=' + encodeURIComponent(q.trim())) }}>
        <Icon name="search" size={15} />
        <input placeholder="搜索配置 key 或 value…" value={q} onChange={e => setQ(e.target.value)} />
      </form>
    </div>
  )
}
