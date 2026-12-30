import type { AuthState, Page } from '../nav'
import { OverviewPage } from './OverviewPage'
import { RepositoriesPage } from './RepositoriesPage'
import { SearchPage } from './SearchPage'
import { McpUsagePage } from './McpUsagePage'
import { AccountPage } from './AccountPage'
import { UsersPage } from './UsersPage'
import { AnalyticsPage } from './AnalyticsPage'
import { McpAdminPage } from './McpAdminPage'
import { InfrastructurePage } from './InfrastructurePage'
import { QuotaPage } from './QuotaPage'
import { AnnouncementsPage } from './AnnouncementsPage'
import { AuditPage } from './AuditPage'

// PageContent maps the active console page to its screen; `refresh` bumps on
// SSE index events so data pages can reload, `onAccount` keeps changes to the
// account, `onDirty` reports unsaved edits.
export function PageContent({page,auth,refresh,onAccount,onNavigate,onDirty}:{page:Page;auth:AuthState;refresh:number;onAccount:(change:Partial<AuthState>)=>void;onNavigate:(page:Page)=>void;onDirty:(dirty:boolean)=>void}){
  switch(page){
    case'repositories':return <RepositoriesPage key='mine' refresh={refresh}/>
    case'search':return <SearchPage/>
    case'mcp-usage':return <McpUsagePage/>
    case'account':return <AccountPage auth={auth} onAccount={onAccount}/>
    case'users':return <UsersPage/>
    case'analytics':return <AnalyticsPage/>
    case'all-repositories':return <RepositoriesPage key='all' admin refresh={refresh}/>
    case'mcp-admin':return <McpAdminPage/>
    case'infrastructure':return <InfrastructurePage onDirty={onDirty}/>
    case'quota':return <QuotaPage/>
    case'announcements':return <AnnouncementsPage/>
    case'audit':return <AuditPage/>
    default:return <OverviewPage refresh={refresh} onNavigate={onNavigate}/>
  }
}
