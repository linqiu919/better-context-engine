import { SettingsFrame } from '../components/PageHeader'
import { Tabs } from '../components/Tabs'
import { useI18n } from '../i18n'
import { configPath, configTab, sectionOf, settingsPath } from '../nav'
import type { AuthState, Route } from '../nav'
import type { Team } from '../types'
import { MyUsagePage, ProfilePage, SecurityPage, TokensPage } from './AccountPages'
import { AllProjectsPage } from './AllProjectsPage'
import { AnalyticsPage } from './AnalyticsPage'
import { AnnouncementsPage } from './AnnouncementsPage'
import { AuditPage } from './AuditPage'
import { InfrastructurePage } from './InfrastructurePage'
import { McpAdminPage } from './McpAdminPage'
import { ModelCallsPage } from './ModelCallsPage'
import { QuotaPage } from './QuotaPage'
import { TeamMembersPage } from './TeamMembersPage'
import { TeamReposPage } from './TeamReposPage'
import { TeamSettingsPage } from './TeamSettingsPage'
import { TeamsPage } from './TeamsPage'
import { TeamTokensPage } from './TeamTokensPage'
import { UsersPage } from './UsersPage'

type SettingsRoute=Extract<Route,{view:'settings'}>

// SettingsPage shows one section of the settings: its title and tabs, and the
// page behind the open tab. team is the one whose space is open; onTeams loads
// the user's teams again.
export function SettingsPage({route,auth,team,refresh,onAccount,onTeams,onNavigate,onDirty}:{route:SettingsRoute;auth:AuthState;team?:Team;refresh:number;onAccount:(change:Partial<AuthState>)=>void;onTeams:()=>Promise<void>;onNavigate:(path:string)=>void;onDirty:(dirty:boolean)=>void}){
  const {t}=useI18n()
  const {section,tab}=route,{label,tabs}=sectionOf(section),config=configTab(route)
  const kind=config?'infrastructure':section==='health'&&!tab?'analytics':section==='retrieval'?'quota':section
  const page=()=>{
    // One element for every part of the system configuration, so the draft
    // survives moving between them.
    if(config)return <InfrastructurePage key="config" tab={config} onOpen={next=>onNavigate(configPath(next))} onDirty={onDirty} onTeams={onTeams}/>
    if(team)switch(section){
      case'members':return <TeamMembersPage team={team} auth={auth} onTeams={onTeams}/>
      case'repos':return <TeamReposPage team={team}/>
      case'team-tokens':return <TeamTokensPage team={team}/>
      case'team-audit':return <AuditPage key="team" team={team}/>
      case'team':return <TeamSettingsPage team={team} auth={auth} onTeams={onTeams} onNavigate={onNavigate}/>
    }
    switch(section){
      case'security':return <SecurityPage auth={auth} onAccount={onAccount}/>
      case'tokens':return <TokensPage auth={auth} onAccount={onAccount}/>
      case'usage':return tab?<ModelCallsPage key="mine" mine/>:<MyUsagePage admin={auth.user.role==='admin'}/>
      case'users':return <UsersPage/>
      case'teams':return <TeamsPage auth={auth} onTeams={onTeams}/>
      case'projects':return <AllProjectsPage refresh={refresh}/>
      case'health':return tab?<McpAdminPage/>:<AnalyticsPage/>
      case'retrieval':return <QuotaPage teams={!!auth.team_mode}/>
      case'notify':return <AnnouncementsPage/>
      case'audit':return tab?<ModelCallsPage key="all" onAccount={onAccount}/>:<AuditPage/>
      default:return <ProfilePage auth={auth} onAccount={onAccount}/>
    }
  }
  return <div className={`page-container page-${kind}`}>
    <SettingsFrame title={t(label)} tabs={tabs&&<Tabs value={tab} label={t(label)} onChange={next=>onNavigate(settingsPath(section,next))} items={tabs.map(([key,name])=>({key,label:t(name)}))}/>}>
      {page()}
    </SettingsFrame>
  </div>
}
