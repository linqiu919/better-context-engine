import { Loading } from '@geist-ui/core'
import { Box, Search, Sparkles, Users } from '../icons'
import { Button } from '../components/Button'
import { api } from '../api'
import { isManager, settingsPath } from '../nav'
import type { ProjectMemory, Team, TeamDetail, TeamUsageRow } from '../types'
import { useI18n } from '../i18n'
import { LoadError } from '../components/LoadError'
import { MemoryUse } from '../components/MemoryUse'
import { PageHeader } from '../components/PageHeader'
import { QuotaBar } from '../components/QuotaBar'
import { teamApi } from '../components/TeamModals'
import { useResource } from '../hooks/useResource'
import { bytes } from '../lib/format'
import type { ProjectList } from '../lib/projects'
import { UsageTrend, usageDays, usageTotal, useUsageChange } from './usageShared'

const TOP=8

// TeamOverviewPage: how a team uses its cloud projects. Only those who manage
// the team see who called.
export function TeamOverviewPage({team,list,memories,refresh,onNavigate}:{team:Team;list:ProjectList;memories:ProjectMemory[];refresh:number;onNavigate:(path:string)=>void}){
  const {t}=useI18n()
  const change=useUsageChange()
  const core=useResource(()=>Promise.all([
    api<TeamDetail>(teamApi(team.id)),
    api<{usage:TeamUsageRow[];by_member:boolean}>(teamApi(team.id,'/usage?days=14')),
  ]).then(([detail,{usage,by_member}])=>({detail,usage,by_member,days:usageDays(usage.map(u=>({day:u.day,endpoint:u.endpoint,calls:u.count,units:0})),14)})),[team.id,refresh])
  if(!core.data)return core.error?<LoadError error={core.error} onRetry={core.reload}/>:<Loading/>
  const {detail,usage,by_member,days}=core.data
  const week=days.slice(7),before=days.slice(0,7),searches=usageTotal(week,'retrieval'),enhances=usageTotal(week,'enhance')
  const failed=list.rows.filter(p=>p.git?.status==='error').length
  const callers=new Map<string,number>()
  for(const u of usage){const name=u.user_id?u.username:t('Team tokens');callers.set(name,(callers.get(name)||0)+u.count)}
  const bars=[...callers].sort((a,b)=>b[1]-a[1]).slice(0,TOP)
  return <>
    <PageHeader title={t('Overview')} actions={isManager(team)&&<Button auto scale={.7} onClick={()=>onNavigate(settingsPath('members'))}>{t('Manage members')}</Button>}/>
    {core.error&&<LoadError error={core.error} onRetry={core.reload}/>}
    <div className="stats">
      <div><span><Search size={15}/>{t('Searches, last 7 days')}</span><strong>{searches.toLocaleString('en')}</strong><small>{change(searches,usageTotal(before,'retrieval'),7)}</small></div>
      <div><span><Sparkles size={15}/>{t('Prompt enhancements, last 7 days')}</span><strong>{enhances.toLocaleString('en')}</strong><small>{change(enhances,usageTotal(before,'enhance'),7)}</small></div>
      <div><span><Users size={15}/>{t('Members')}</span><strong>{detail.members}</strong><small>{t('Owner: {name}',{name:detail.owner_name})}</small></div>
      <div><span><Box size={15}/>{t('Projects')}</span><strong>{list.projects.length}</strong><small>{failed>0?t('{n} failed to sync',{n:failed}):''}</small></div>
    </div>
    <div className="overview-grid">
      <section><h2>{t('Calls, last 14 days')}</h2><UsageTrend rows={days} endpoints={['retrieval','enhance']}/></section>
      <section><h2>{t('Storage')}</h2><div className="quota-list"><QuotaBar label={t('Cloud projects')} used={detail.storage_bytes} limit={detail.storage_limit*1048576} format={bytes}/></div>
        {by_member&&<><h2 className="second">{t('Calls by member, last 14 days')}</h2>
          {bars.length?<ul className="project-bars">{bars.map(([name,count])=><li key={name}><strong title={name}>{name}</strong><span>{count.toLocaleString('en')}</span><i><u style={{width:`${count/bars[0][1]*100}%`}}/></i></li>)}</ul>
          :<p className="chart-empty">{t('No calls in this period.')}</p>}</>}
      </section>
      {memories.length>0&&<MemoryUse memories={memories} onOpen={()=>onNavigate('memory')}/>}
    </div>
  </>
}
