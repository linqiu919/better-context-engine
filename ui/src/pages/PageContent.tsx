import { lazy, Suspense } from 'react'
import type { AuthState, Page } from '../nav'
import { Loading } from '../components/ui'

// Route-level code splitting: heavy charting pages (recharts) and admin panels
// load on demand instead of bloating the initial entry bundle.
const OverviewPage = lazy(() => import('./OverviewPage').then(m => ({ default: m.OverviewPage })))
const RepositoriesPage = lazy(() => import('./RepositoriesPage').then(m => ({ default: m.RepositoriesPage })))
const SearchPage = lazy(() => import('./SearchPage').then(m => ({ default: m.SearchPage })))
const McpUsagePage = lazy(() => import('./McpUsagePage').then(m => ({ default: m.McpUsagePage })))
const AccountPage = lazy(() => import('./AccountPage').then(m => ({ default: m.AccountPage })))
const UsersPage = lazy(() => import('./UsersPage').then(m => ({ default: m.UsersPage })))
const AnalyticsPage = lazy(() => import('./AnalyticsPage').then(m => ({ default: m.AnalyticsPage })))
const McpAdminPage = lazy(() => import('./McpAdminPage').then(m => ({ default: m.McpAdminPage })))
const InfrastructurePage = lazy(() => import('./InfrastructurePage').then(m => ({ default: m.InfrastructurePage })))
const QuotaPage = lazy(() => import('./QuotaPage').then(m => ({ default: m.QuotaPage })))
const AnnouncementsPage = lazy(() => import('./AnnouncementsPage').then(m => ({ default: m.AnnouncementsPage })))
const AuditPage = lazy(() => import('./AuditPage').then(m => ({ default: m.AuditPage })))

// PageContent maps the active console page to its screen; `refresh` bumps on
// SSE index events so data pages can reload.
export function PageContent({page,auth,refresh}:{page:Page;auth:AuthState;refresh:number}){
  const view = (() => {
    switch(page){
      case'repositories':return <RepositoriesPage key='mine' refresh={refresh}/>
      case'search':return <SearchPage/>
      case'mcp-usage':return <McpUsagePage/>
      case'account':return <AccountPage user={auth.user}/>
      case'users':return <UsersPage/>
      case'analytics':return <AnalyticsPage/>
      case'all-repositories':return <RepositoriesPage key='all' admin refresh={refresh}/>
      case'mcp-admin':return <McpAdminPage/>
      case'infrastructure':return <InfrastructurePage/>
      case'quota':return <QuotaPage/>
      case'announcements':return <AnnouncementsPage/>
      case'audit':return <AuditPage/>
      default:return <OverviewPage refresh={refresh}/>
    }
  })()
  return <Suspense fallback={<div className="center"><Loading/></div>}>{view}</Suspense>
}
