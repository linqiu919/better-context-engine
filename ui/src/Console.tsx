import { useCallback, useEffect, useRef, useState } from 'react'
import { Button, Loading } from '@geist-ui/core'
import { api, jsonBody } from './api'
import type { Announcement, MemoryList, RuleList } from './types'
import { Bell, BookOpen, Box, Brain, ChevronLeft, Menu, PieChart, Search } from './icons'
import { Markdown } from './Markdown'
import { useI18n } from './i18n'
import { configTab, openSections, parsePath, pathOf, projectPath, settingsPath } from './nav'
import type { AuthState, Route, Section } from './nav'
import { formatDate } from './lib/format'
import { inSpace, isTodo } from './lib/memories'
import { loadProjects } from './lib/projects'
import { AccountMenu } from './components/AccountMenu'
import { ConfirmModal } from './components/ConfirmModal'
import { ErrorBoundary } from './components/ErrorBoundary'
import { LoadError } from './components/LoadError'
import { NavItem } from './components/NavItem'
import { SiteMark, useSite } from './components/Site'
import { SpaceSwitch } from './components/SpaceSwitch'
import { CreateTeamModal, JoinTeam } from './components/TeamModals'
import { UpdateDialog, UpgradeNote } from './components/UpdateDialog'
import { useGlide } from './hooks/useGlide'
import { useResource, waiting } from './hooks/useResource'
import { MemoryPage } from './pages/MemoryPage'
import { OverviewPage } from './pages/OverviewPage'
import { ProjectPage } from './pages/ProjectPage'
import { ProjectsPage } from './pages/ProjectsPage'
import { RuleImportPage } from './pages/RuleImportPage'
import { RulesPage } from './pages/RulesPage'
import { SettingsPage } from './pages/SettingsPage'
import { TeamOverviewPage } from './pages/TeamOverviewPage'
import { WelcomePage } from './pages/WelcomePage'

const RECENT=5
const SPACE_KEY='bce-space'
const readRoute=():Route=>parsePath(location.hash.slice(1))||{view:'overview'}

// Console is the signed-in shell: sidebar, hash routing, the SSE refresh signal
// and the notes shown once (announcement, new version, upgrade).
export function Console({auth,version,invite,onInviteClosed,onAccount,onExpired,onSignOut,dark,toggleTheme}:{auth:AuthState;version?:string;invite:string;onInviteClosed:()=>void;onAccount:(change:Partial<AuthState>)=>void;onExpired:()=>void;onSignOut:()=>void;dark:boolean;toggleTheme:()=>void}){
  const {t,language}=useI18n()
  const site=useSite()
  // The page follows the hash both ways: navigate() writes it and the
  // hashchange listener reads it back, so Back/Forward switch pages too.
  const [route,setRoute]=useState<Route>(readRoute)
  const [refresh,setRefresh]=useState(0)
  const [mobileNav,setMobileNav]=useState(false)
  // The event stream dropped after it had worked; the browser retries.
  const [offline,setOffline]=useState(false)
  // The space whose projects are shown: the user's own ('') or a team's. The
  // page stays in the previous one until the projects of the next are there.
  const teams=auth.teams||[]
  const [chosen,setChosen]=useState(()=>localStorage.getItem(SPACE_KEY)||'')
  const space=auth.team_mode&&teams.some(v=>v.id===chosen)?chosen:''
  const projects=useResource(()=>loadProjects(space),[refresh,space])
  const rules=useResource(()=>api<RuleList>('/api/v1/rules'),[refresh])
  const memories=useResource(()=>api<MemoryList>('/api/v1/memories'),[refresh,auth.user.memory_off])
  const [creatingTeam,setCreatingTeam]=useState(false)
  // Teams change by what others do, too: whoever cannot open one any more gets
  // their own space back.
  const updateTeams=useCallback((also:Partial<AuthState>={})=>api<AuthState>('/api/v1/me').then(({team_mode,can_create_team,teams})=>onAccount({team_mode,can_create_team,teams,...also}),()=>onAccount(also)),[onAccount])
  useEffect(()=>{if(space&&projects.error)void updateTeams()},[space,projects.error,updateTeams])
  const [updating,setUpdating]=useState(false)
  const path=pathOf(route)
  // Addresses from earlier versions become the current ones.
  useEffect(()=>{if(location.hash.slice(1)!==path)history.replaceState(null,'','#'+path)},[path])

  // Latest undismissed announcement, shown once as a popup after sign-in;
  // dismissing it is recorded server-side until a newer one is published.
  const [announcement,setAnnouncement]=useState<Announcement|null>(null)
  useEffect(()=>{let alive=true;api<{announcement:Announcement|null}>('/api/v1/me/announcement').then(v=>{if(alive)setAnnouncement(v.announcement)}).catch(()=>{});return()=>{alive=false}},[])
  const dismissAnnouncement=()=>{if(!announcement)return;const id=announcement.id;setAnnouncement(null);api('/api/v1/me/announcement/dismiss',{method:'POST',...jsonBody({id})}).catch(()=>{})}
  // The menu reopens the latest announcement on demand: ?latest=1 skips the
  // dismissal filter, since dismissing only silences the sign-in popup.
  const [noAnnouncement,setNoAnnouncement]=useState(false)
  const showLatestAnnouncement=()=>{api<{announcement:Announcement|null}>('/api/v1/me/announcement?latest=1').then(v=>{if(v.announcement)setAnnouncement(v.announcement);else setNoAnnouncement(true)}).catch(()=>{})}
  useEffect(()=>{if(!noAnnouncement)return;const timer=window.setTimeout(()=>setNoAnnouncement(false),3000);return()=>window.clearTimeout(timer)},[noAnnouncement])

  // Leaving a page with unsaved edits asks first. Back/Forward has already
  // moved the hash by then, so the current page is put back until confirmed.
  // The parts of the system configuration share one draft, so moving between
  // them keeps it.
  const unsaved=useRef(false)
  const onDirty=useCallback((dirty:boolean)=>{unsaved.current=dirty},[])
  const current=useRef(route);current.current=route
  const [leaving,setLeaving]=useState<Route|null>(null)
  const loses=(next:Route)=>unsaved.current&&pathOf(next)!==pathOf(current.current)&&!(configTab(next)&&configTab(current.current))
  useEffect(()=>{const onHash=()=>{
    const next=parsePath(location.hash.slice(1))
    if(!next)return
    if(loses(next)){history.pushState(null,'','#'+pathOf(current.current));setLeaving(next);return}
    setRoute(next)
  };window.addEventListener('hashchange',onHash);return()=>window.removeEventListener('hashchange',onHash)},[])
  const navigate=useCallback((to:string)=>{
    setMobileNav(false)
    const next=parsePath(to)
    if(!next)return
    if(loses(next)){setLeaving(next);return}
    location.hash=pathOf(next);setRoute(next)
  },[])
  const openSpace=(id:string)=>{
    localStorage.setItem(SPACE_KEY,id);setChosen(id)
    if(current.current.view==='project')navigate('projects')
  }
  const enterTeam=async(id:string)=>{await updateTeams();openSpace(id);navigate('overview')}
  const leave=()=>{if(!leaving)return;unsaved.current=false;setLeaving(null);location.hash=pathOf(leaving);setRoute(leaving)}
  useEffect(()=>{document.querySelector('.main')?.scrollTo(0,0)},[path])
  // Where "back" in the settings leads.
  const origin=useRef('overview')
  if(route.view!=='settings')origin.current=path

  // Every search publishes latency.updated, so on a busy server it would
  // reload the open list page several times a second; it is coalesced to at
  // most one refresh per 15s (trailing, so the last search still shows).
  // Indexing and project events stay immediate. Events sent while the stream
  // was down are not replayed, so every reconnect triggers one refresh.
  useEffect(()=>{
    const update=()=>setRefresh(v=>v+1);let last=0;let timer:number|undefined
    const throttled=()=>{if(timer!==undefined)return;const wait=Math.max(0,last+15000-Date.now());timer=window.setTimeout(()=>{timer=undefined;last=Date.now();update()},wait)}
    let stream:EventSource|undefined,retry:number|undefined,backoff=1000,opened=false,disposed=false
    const connect=()=>{
      const s=stream=new EventSource('/api/v1/events')
      s.onopen=()=>{setOffline(false);backoff=1000;if(opened)update();opened=true}
      s.onerror=()=>{
        if(disposed)return
        setOffline(opened)
        if(s.readyState===EventSource.CLOSED){
          s.close()
          const again=()=>{retry=window.setTimeout(connect,backoff);backoff=Math.min(backoff*2,30000)}
          // EventSource does not expose HTTP status codes: check /api/v1/me
          // before scheduling a retry so an expired session (401) stops
          // reconnecting immediately instead of looping forever.
          fetch('/api/v1/me',{credentials:'same-origin'}).then(res=>{
            if(disposed)return
            if(res.status===401){disposed=true;onExpired();return}
            again()
          }).catch(()=>{if(!disposed)again()})
        }
      }
      for(const e of ['repository.updated','index.completed','index.failed','project.pending','project.published','project.sync'])s.addEventListener(e,update)
      s.addEventListener('latency.updated',throttled)
    }
    connect()
    return()=>{disposed=true;stream?.close();window.clearTimeout(retry);if(timer!==undefined)window.clearTimeout(timer)}
  },[onExpired])

  if(auth.choose_usage)return <WelcomePage user={auth.user} onDone={()=>void updateTeams({choose_usage:false})}/>
  if(waiting(projects,rules,memories))return <div className="center"><Loading/></div>
  if(!projects.data)return <div className="center"><LoadError error={projects.error} onRetry={projects.reload}/></div>
  const team=teams.find(v=>v.id===projects.data!.space)
  // Settings the user may not open, or those of a team outside its space, show
  // their own instead (typed or restored address).
  const sections=openSections(auth,team)
  const shown:Route=route.view==='settings'&&!Object.values(sections).some(group=>group.some(s=>s.key===route.section))?{view:'settings',section:'profile',tab:''}:route
  const known=memories.data,todo=known?known.memories.filter(m=>isTodo(m)&&inSpace(m,known,team?.id)).length:0
  const go=(to:string)=>({href:'#'+to,onClick:()=>navigate(to)})
  const list=projects as typeof projects&{data:NonNullable<typeof projects.data>}
  return <div className="app-shell">
    {mobileNav&&<button className="mobile-backdrop" aria-label={t('Close navigation')} onClick={()=>setMobileNav(false)}/>}
    <aside className={`sidebar ${mobileNav?'mobile-open':''}`} aria-label={t('Navigation')}>
      {shown.view==='settings'
        ?<SettingsNav groups={[[t('Personal settings'),sections.personal],[team?.name||'',sections.team],[t('Platform'),sections.platform]]} active={shown.section} onBack={()=>navigate(origin.current)} onNavigate={navigate}/>
        :<>
          {auth.team_mode&&(teams.length>0||auth.can_create_team)
            ?<SpaceSwitch teams={teams} team={team} canCreate={!!auth.can_create_team} onChoose={openSpace} onCreate={()=>setCreatingTeam(true)}/>
            :<div className="brand"><SiteMark/><strong title={site.company_name||'Better Context Engine'}>{site.company_name||'BCE'}</strong></div>}
          <NavList active={path}>
            <NavItem label={t('Overview')} icon={PieChart} active={shown.view==='overview'} {...go('overview')}/>
            <NavItem label={t('Projects')} icon={Box} active={shown.view==='projects'} {...go('projects')}/>
            <NavItem label={t('Rules')} icon={BookOpen} active={shown.view==='rules'||shown.view==='rule-import'} {...go('rules')}/>
            <NavItem label={t('Memories')} icon={Brain} count={todo} active={shown.view==='memory'} {...go('memory')}/>
            {list.data.projects.length>0&&<span className="nav-label">{t('Recent projects')}</span>}
            {list.data.projects.slice(0,RECENT).map(p=><NavItem key={p.name} label={p.name} active={shown.view==='project'&&shown.name===p.name} {...go(projectPath(p.name))}/>)}
          </NavList>
          <AccountMenu auth={auth} version={version} offline={offline} dark={dark} toggleTheme={toggleTheme} onNavigate={navigate} onAnnouncement={showLatestAnnouncement} onUpdate={()=>setUpdating(true)} onSignOut={onSignOut}/>
        </>}
    </aside>
    <main className="main">
      <header className="topbar">
        <button className="icon-button" onClick={()=>setMobileNav(true)} aria-label={t('Open navigation')}><Menu size={18}/></button><strong>{team?.name||site.company_name||'BCE'}</strong>
      </header>
      <ErrorBoundary resetKey={path+list.data.space}>
        {shown.view==='settings'?<SettingsPage key={list.data.space} route={shown} auth={auth} team={team} refresh={refresh} onAccount={onAccount} onTeams={updateTeams} onNavigate={navigate} onDirty={onDirty}/>
        :<div className={`page-container page-${shown.view}${shown.view==='project'&&shown.tab==='search'?' page-search':''}`}>
          {shown.view==='projects'?<ProjectsPage key={list.data.space} list={list} rules={rules.data} memories={known} team={team} onNavigate={navigate}/>
          :shown.view==='project'?<ProjectPage key={shown.name} name={shown.name} tab={shown.tab} list={list} rules={rules} memories={memories} teams={teams} team={team} refresh={refresh} onNavigate={navigate}/>
          :shown.view==='rules'?<RulesPage key={list.data.space} rules={rules} team={team} refresh={refresh} onNavigate={navigate}/>
          :shown.view==='memory'?<MemoryPage key={list.data.space} memories={memories} team={team} onRules={rules.reload} onNavigate={navigate}/>
          :shown.view==='rule-import'?<RuleImportPage key={path} rules={rules} team={team} project={shown.project} file={shown.file} onNavigate={navigate} onDirty={onDirty}/>
          :team?<TeamOverviewPage key={team.id} team={team} list={list.data} refresh={refresh} onNavigate={navigate}/>
          :<OverviewPage refresh={refresh} list={list.data} missingCalls={auth.model_calls_missing} onNavigate={navigate}/>}
        </div>}
      </ErrorBoundary>
    </main>
    {announcement&&<div className="modal-backdrop"><div className="modal-card announcement-card" role="dialog" aria-modal="true" aria-label={t('Announcement')}>
      <span className="announcement-kicker"><Bell size={13}/>{t('Announcement')}</span>
      <h3>{announcement.title}</h3>
      <div className="announcement-body"><Markdown source={announcement.content}/></div>
      <div className="modal-actions announcement-actions"><small>{formatDate(announcement.created_at,language)}</small><Button auto scale={.8} type="secondary" onClick={dismissAnnouncement}>{t('Got it')}</Button></div>
    </div></div>}
    {noAnnouncement&&<div className="upgrade-note" role="status"><p>{t('No announcements yet.')}</p></div>}
    {invite&&!announcement&&<JoinTeam token={invite} onClose={onInviteClosed} onJoined={id=>{onInviteClosed();void enterTeam(id)}}/>}
    {creatingTeam&&<CreateTeamModal me={auth.user.id} onClose={()=>setCreatingTeam(false)} onCreated={created=>{setCreatingTeam(false);void enterTeam(created.id)}}/>}
    {leaving&&<ConfirmModal title={t('Leave without saving?')} text={t('Changes on this page have not been saved and will be lost.')} confirmLabel={t('Leave')} danger onCancel={()=>setLeaving(null)} onConfirm={leave}/>}
    {updating&&auth.update&&<UpdateDialog update={auth.update} version={version} onClose={()=>setUpdating(false)} onSkipped={()=>{setUpdating(false);onAccount({update:undefined})}}/>}
    {auth.upgraded&&!announcement&&<UpgradeNote version={version}/>}
  </div>
}

// NavList slides one highlight between its entries.
function NavList({active,children}:{active:string;children:React.ReactNode}){
  const {language}=useI18n()
  const glide=useGlide<HTMLElement>('.nav-item',[active,language,children])
  return <nav className="sidebar-nav glide" ref={glide.ref} {...glide.handlers}>{glide.layer}{children}</nav>
}

// SettingsNav replaces the sidebar inside the settings. Searching lists the
// sections with a matching name or setting, and says which setting matched.
function SettingsNav({groups,active,onBack,onNavigate}:{groups:[string,Section[]][];active:string;onBack:()=>void;onNavigate:(path:string)=>void}){
  const {t}=useI18n()
  const [query,setQuery]=useState('')
  const q=query.trim().toLowerCase()
  const hit=(s:Section)=>{const has=(v:string)=>t(v).toLowerCase().includes(q)||v.toLowerCase().includes(q);return has(s.label)?'':[...s.tabs?.map(([,label])=>label)||[],...s.finds].find(has)}
  const shown=groups.map(([label,sections])=>[label,sections.map(s=>[s,q?hit(s):''] as const).filter(([,found])=>found!==undefined)] as const).filter(([,sections])=>sections.length>0)
  return <>
    <button type="button" className="settings-back" onClick={onBack}><ChevronLeft size={17}/><strong>{t('Settings')}</strong></button>
    <label className="settings-search"><Search size={15}/><input value={query} onChange={e=>setQuery(e.target.value)} placeholder={t('Search settings')} aria-label={t('Search settings')}
      onKeyDown={e=>{const first=shown[0]?.[1][0]?.[0];if(e.key==='Enter'&&q&&first)onNavigate(settingsPath(first.key));if(e.key==='Escape')setQuery('')}}/></label>
    <NavList active={active+q}>
      {shown.map(([label,sections])=><div key={label} className="nav-group"><span className="nav-label" title={label}>{label}</span>
        {sections.map(([s,found])=><NavItem key={s.key} label={found?`${t(s.label)} · ${t(found)}`:t(s.label)} active={active===s.key} href={'#'+settingsPath(s.key)} onClick={()=>onNavigate(settingsPath(s.key))}/>)}</div>)}
      {!shown.length&&<p className="nav-empty">{t('No matching settings.')}</p>}
    </NavList>
  </>
}
