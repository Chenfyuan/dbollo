import { createContext, ReactNode, useContext, useEffect, useState } from 'react'
import { Link, Navigate, NavLink, Route, Routes, useLocation, useNavigate } from 'react-router-dom'
import { ChevronsUpDown, Monitor, Moon, PanelLeft, Sun } from 'lucide-react'
import { get, Me, post, setUnauthorizedHandler } from './api'
import { Content, Empty, Icon, Logo } from './ui'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { useTheme } from '@/hooks/use-theme'
import Login from './pages/Login'
import Dashboard from './pages/Dashboard'
import AppPage from './pages/AppPage'
import AppSettings from './pages/AppSettings'
import Requests from './pages/Requests'
import Compare from './pages/Compare'
import Search from './pages/Search'
import Audit from './pages/Audit'
import Users from './pages/Users'
import Account, { PasswordForm } from './pages/Account'
import ReleaseControls from './pages/ReleaseControls'
import ImportPage from './pages/Backup'

interface Session { me: Me; setMe: (m: Me | null) => void; openRequests: number; refreshCounts: () => void }
const SessionCtx = createContext<Session>(null as any)
export const useSession = () => useContext(SessionCtx)
const MobileNavCtx = createContext<() => void>(() => {})

export default function App() {
  const [me, setMe] = useState<Me | null | undefined>(undefined)
  const [openRequests, setOpen] = useState(0)
  const [mobileNav, setMobileNav] = useState(false)
  const nav = useNavigate()
  const loc = useLocation()

  useEffect(() => {
    setUnauthorizedHandler(() => { setMe(null) })
    get<Me>('/api/me').then(setMe).catch(() => setMe(null))
  }, [])
  const refreshCounts = () => { get('/api/requests?status=open').then((r: any[]) => setOpen(r.filter(x => x.canReview).length)).catch(() => {}) }
  useEffect(() => { if (me && !me.mustChangePassword) refreshCounts() }, [me, loc.pathname])
  useEffect(() => setMobileNav(false), [loc.pathname])

  if (me === undefined) return null
  if (me === null) {
    return (
      <Routes>
        <Route path="/login" element={<Login onLogin={m => { setMe(m); nav(new URLSearchParams(loc.search).get('next') || '/') }} />} />
        <Route path="*" element={<Navigate to={'/login' + (loc.pathname !== '/' && loc.pathname !== '/login' ? '?next=' + encodeURIComponent(loc.pathname + loc.search) : '')} replace />} />
      </Routes>
    )
  }
  if (me.mustChangePassword) {
    return (
      <SessionCtx.Provider value={{ me, setMe, openRequests, refreshCounts }}>
        <ForcedPasswordChange me={me} onDone={() => setMe({ ...me, mustChangePassword: false })} onLogout={async () => { await post('/api/logout'); setMe(null) }} />
      </SessionCtx.Provider>
    )
  }
  return (
    <SessionCtx.Provider value={{ me, setMe, openRequests, refreshCounts }}>
      <MobileNavCtx.Provider value={() => setMobileNav(o => !o)}>
        <div className="flex min-h-screen bg-sidebar">
          {mobileNav && <div className="fixed inset-0 z-30 bg-black/40 lg:hidden" onClick={() => setMobileNav(false)} />}
          <Sidebar me={me} openRequests={openRequests} onLogout={async () => {
            // signed in through single sign-on: end the session there too
            const r = await post<{ redirect?: string }>('/api/logout').catch(() => null)
            if (r?.redirect) window.location.assign(r.redirect)
            else setMe(null)
          }} open={mobileNav} />
          <main className="flex min-w-0 flex-1 flex-col bg-background lg:my-2 lg:mr-2 lg:rounded-xl lg:border lg:shadow-sm">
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
              <Route path="/import" element={<ImportPage />} />
              <Route path="/account" element={<Account />} />
              <Route path="/users" element={me.admin ? <Users /> : <Navigate to="/" />} />
              <Route path="/login" element={<Navigate to="/" />} />
              <Route path="*" element={<><Topbar><b>页面不存在</b></Topbar><Content><Empty icon="search" title="页面不存在"><Link to="/" className="font-medium text-foreground underline underline-offset-4">返回概览</Link></Empty></Content></>} />
            </Routes>
          </main>
        </div>
      </MobileNavCtx.Provider>
    </SessionCtx.Provider>
  )
}

function ForcedPasswordChange({ me, onDone, onLogout }: { me: Me; onDone: () => void; onLogout: () => void }) {
  return (
    <div className="flex min-h-screen items-center justify-center bg-muted/30 p-6">
      <div className="w-full max-w-md rounded-xl border bg-background p-8 shadow-sm">
        <div className="mb-6 flex items-center gap-2.5"><Logo size={30} /><span className="font-semibold">Dbollo</span><span className="text-sm text-muted-foreground">大菠萝配置中心</span></div>
        <h1 className="text-xl font-semibold tracking-tight">请先设置自己的密码</h1>
        <p className="mb-6 mt-1.5 text-sm leading-relaxed text-muted-foreground">
          {me.display || me.user}，你现在用的是一次性密码或旧的默认密码。设置新密码后才能继续使用控制台。
        </p>
        <PasswordForm forced onDone={onDone} />
        <button type="button" className="mt-6 text-sm text-muted-foreground underline-offset-4 hover:underline" onClick={onLogout}>退出登录</button>
      </div>
    </div>
  )
}

function NavItem({ to, icon, children, end, badge }: { to: string; icon: string; children: ReactNode; end?: boolean; badge?: number }) {
  return (
    <NavLink to={to} end={end} className={({ isActive }) => cn(
      'group flex h-8 items-center gap-2.5 rounded-md px-2.5 text-[13.5px] font-medium text-sidebar-foreground transition-colors hover:bg-sidebar-accent hover:text-foreground',
      isActive && 'bg-background text-foreground shadow-sm ring-1 ring-sidebar-border',
    )}>
      <Icon name={icon} size={16} className="text-muted-foreground transition-colors group-hover:text-foreground" />
      <span className="truncate">{children}</span>
      {badge ? <span className="ml-auto grid h-5 min-w-5 place-items-center rounded-full bg-primary px-1.5 text-[11px] font-semibold tabular-nums text-primary-foreground">{badge}</span> : null}
    </NavLink>
  )
}

function Sidebar({ me, openRequests, onLogout, open }: { me: Me; openRequests: number; onLogout: () => void; open: boolean }) {
  const nav = useNavigate()
  const { theme, setTheme } = useTheme()
  const name = me.display || me.user
  return (
    <aside className={cn(
      'fixed inset-y-0 left-0 z-40 flex w-60 shrink-0 flex-col border-r border-sidebar-border bg-sidebar px-3 py-4 transition-transform lg:sticky lg:top-0 lg:h-screen lg:translate-x-0 lg:border-r-0',
      open ? 'translate-x-0' : '-translate-x-full',
    )}>
      <Link to="/" className="mb-6 flex items-center gap-2.5 px-2 text-foreground">
        <Logo size={30} />
        <div className="leading-tight">
          <div className="text-[15px] font-semibold tracking-tight">Dbollo</div>
          <div className="text-[11.5px] text-muted-foreground">大菠萝配置中心</div>
        </div>
      </Link>
      <div className="mb-1.5 px-2.5 text-[11px] font-medium tracking-wider text-muted-foreground/70">工作台</div>
      <nav className="flex flex-col gap-0.5">
        <NavItem to="/" icon="home" end>概览</NavItem>
        <NavItem to="/apps" icon="apps">应用</NavItem>
        <NavItem to="/requests" icon="check" badge={openRequests}>发布审批</NavItem>
        <NavItem to="/controls" icon="lock">发布管控</NavItem>
      </nav>
      <div className="mb-1.5 mt-6 px-2.5 text-[11px] font-medium tracking-wider text-muted-foreground/70">工具</div>
      <nav className="flex flex-col gap-0.5">
        <NavItem to="/compare" icon="compare">环境对比</NavItem>
        <NavItem to="/search" icon="search">全局搜索</NavItem>
        <NavItem to="/audit" icon="log">审计日志</NavItem>
        <NavItem to="/import" icon="upload">导入配置</NavItem>
        {me.admin && <NavItem to="/users" icon="users">用户与环境</NavItem>}
      </nav>
      <div className="mt-auto">
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <button className="flex w-full items-center gap-2.5 rounded-lg p-2 text-left transition-colors hover:bg-sidebar-accent focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring data-[state=open]:bg-sidebar-accent" aria-label="账号菜单">
              <div className="grid size-8 shrink-0 place-items-center rounded-lg bg-primary text-xs font-semibold text-primary-foreground">{name.slice(0, 1).toUpperCase()}</div>
              <div className="min-w-0 flex-1 leading-tight">
                <div className="truncate text-sm font-medium">{name}</div>
                <div className="truncate text-xs text-muted-foreground">{me.admin ? '管理员' : me.user}</div>
              </div>
              <ChevronsUpDown className="size-4 text-muted-foreground" />
            </button>
          </DropdownMenuTrigger>
          <DropdownMenuContent side="top" align="start" className="w-56">
            <DropdownMenuLabel className="font-normal">
              <div className="text-sm font-medium">{name}</div>
              <div className="text-xs text-muted-foreground">{me.user}</div>
            </DropdownMenuLabel>
            <DropdownMenuSeparator />
            <DropdownMenuItem onSelect={() => nav('/account')}><Icon name="key" />{me.source ? '账号设置' : '账号设置 · 修改密码'}</DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuLabel className="text-xs font-normal text-muted-foreground">外观</DropdownMenuLabel>
            <DropdownMenuItem onSelect={() => setTheme('light')}><Sun />浅色{theme === 'light' && <Icon name="check" className="ml-auto" />}</DropdownMenuItem>
            <DropdownMenuItem onSelect={() => setTheme('dark')}><Moon />深色{theme === 'dark' && <Icon name="check" className="ml-auto" />}</DropdownMenuItem>
            <DropdownMenuItem onSelect={() => setTheme('system')}><Monitor />跟随系统{theme === 'system' && <Icon name="check" className="ml-auto" />}</DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem onSelect={onLogout} className="text-destructive focus:text-destructive"><Icon name="logout" />退出登录</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </aside>
  )
}

function ThemeToggle() {
  const { resolved, setTheme } = useTheme()
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button variant="ghost" size="icon-sm" onClick={() => setTheme(resolved === 'dark' ? 'light' : 'dark')} aria-label="切换浅色 / 深色">
          {resolved === 'dark' ? <Sun /> : <Moon />}
        </Button>
      </TooltipTrigger>
      <TooltipContent>{resolved === 'dark' ? '切换到浅色' : '切换到深色'}</TooltipContent>
    </Tooltip>
  )
}

/** Page top bar: breadcrumbs on the left (children: <Link>, <span>/</span>, <b>), search and theme toggle on the right. */
export function Topbar({ children }: { children?: ReactNode }) {
  const nav = useNavigate()
  const toggle = useContext(MobileNavCtx)
  const [q, setQ] = useState('')
  return (
    <header className="sticky top-0 z-20 flex h-14 shrink-0 items-center gap-3 border-b bg-background/80 px-4 backdrop-blur supports-[backdrop-filter]:bg-background/70 lg:rounded-t-xl lg:px-6">
      <Button variant="ghost" size="icon-sm" className="lg:hidden" onClick={toggle} aria-label="菜单"><PanelLeft /></Button>
      <div className="flex min-w-0 items-center gap-1.5 text-sm text-muted-foreground [&>a:hover]:text-foreground [&>a]:transition-colors [&>b]:truncate [&>b]:font-medium [&>b]:text-foreground [&>span]:text-muted-foreground/50">{children}</div>
      <div className="ml-auto" />
      <form className="relative hidden sm:block" onSubmit={e => { e.preventDefault(); if (q.trim()) nav('/search?q=' + encodeURIComponent(q.trim())) }}>
        <Icon name="search" size={15} className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-muted-foreground" />
        <Input className="h-8 w-72 bg-muted/40 pl-8 shadow-none" placeholder="搜索配置 key 或 value…" value={q} onChange={e => setQ(e.target.value)} />
      </form>
      <ThemeToggle />
    </header>
  )
}
