import { Fragment, useEffect, useState } from 'react'
import { Loading } from '@geist-ui/core'
import { Search } from '../icons'
import { api } from '../api'
import type { BceUsage, BceUsageDay } from '../types'
import { useI18n } from '../i18n'
import { Avatar } from '../components/Avatar'
import { PageHeader } from '../components/PageHeader'
import { Panel } from '../components/Panel'
import { Pagination } from '../components/Pagination'
import { usePaged } from '../hooks/usePaged'
import { formatDay } from '../lib/format'
import { useResource } from '../hooks/useResource'
import { LoadError } from '../components/LoadError'
import { RangeSwitch, USAGE_ENDPOINTS, UsageCell, UsageSummary, type UsageEndpoint, type UsageFilter } from './usageShared'

// Per-user view is merged client-side: the API returns one row per
// (user, endpoint); rows fold into one line per user with the three endpoint
// cells. Sorting, search and paging are client-side too.
type MergedUsage={user_id:string;username:string;avatar_url?:string;last_day:string;per:Record<UsageEndpoint,{calls:number;units:number}>}
const callsOf=(r:MergedUsage,of:UsageFilter)=>of==='all'?USAGE_ENDPOINTS.reduce((s,e)=>s+r.per[e].calls,0):r.per[of].calls

export function McpAdminPage(){
  const {t,language}=useI18n()
  const [days,setDays]=useState(7)
  const [query,setQuery]=useState('')
  const [sort,setSort]=useState<UsageFilter>('all')
  // Rows carry the window they were loaded for (see McpUsagePage). The per-user
  // rows cover the window itself, the daily ones twice that for comparison.
  const loaded=useResource(()=>Promise.all([
    api<{usage:BceUsage[]}>(`/api/v1/admin/ace-usage?days=${days}`),
    api<{daily:BceUsageDay[]}>(`/api/v1/admin/ace-usage?days=${days*2}`),
  ]).then(([users,trend])=>({days,usage:users.usage||[],daily:trend.daily||[]})),[days])
  const data=loaded.data
  const merged=(()=>{
    const by=new Map<string,MergedUsage>()
    for(const r of data?.usage||[]){
      const k=r.user_id||r.username,endpoint=r.endpoint as UsageEndpoint
      const row=by.get(k)||{user_id:r.user_id,username:r.username,avatar_url:r.avatar_url,last_day:r.last_day,per:{retrieval:{calls:0,units:0},upload:{calls:0,units:0},enhance:{calls:0,units:0}}}
      if(USAGE_ENDPOINTS.includes(endpoint))row.per[endpoint]={calls:r.calls,units:r.units}
      if(r.last_day>row.last_day)row.last_day=r.last_day
      by.set(k,row)
    }
    return [...by.values()].sort((a,b)=>callsOf(b,sort)-callsOf(a,sort))
  })()
  const nameOf=(r:MergedUsage)=>r.username==='shared-token'?t('shared-token'):/^team_[0-9a-f]{16,}$/.test(r.username)?t('Disbanded team'):r.username
  const q=query.trim().toLowerCase()
  const visible=q?merged.filter(r=>nameOf(r).toLowerCase().includes(q)):merged
  const pager=usePaged(visible)
  useEffect(()=>pager.setPage(1),[q,sort])
  if(!data)return loaded.error?<LoadError error={loaded.error} onRetry={loaded.reload}/>:<Loading/>
  const total=merged.reduce((s,r)=>s+callsOf(r,'all'),0)
  const sortHead=(of:UsageFilter,label:string)=><th className={of==='all'?undefined:'num'} aria-sort={sort===of?'descending':undefined}>
    <button type="button" className="sort-head" onClick={()=>setSort(of)}>{t(label)}{sort===of&&<span aria-hidden="true"> ↓</span>}</button>
  </th>
  return <div className="page-stack">
    <PageHeader title={t('MCP management')} actions={<RangeSwitch days={days} onChange={setDays}/>}/>
    {loaded.error&&<LoadError error={loaded.error} onRetry={loaded.reload}/>}
    <UsageSummary daily={data.daily} days={data.days} note={t('{n} active accounts',{n:merged.filter(r=>r.user_id).length})}/>
    <Panel title={t('Per-user usage')} flush actions={<label className="table-search compact"><Search size={13}/>
      <input value={query} onChange={e=>setQuery(e.target.value)} placeholder={t('Filter by username')} aria-label={t('Filter by username')}/></label>}>
      {visible.length===0?<p className="panel-note">{t(merged.length?'No matching users.':'No calls in this period.')}</p>:<>
        <div className="data-table-wrap" role="region" tabIndex={0} aria-label={t('Per-user usage')}>
          <table className="data-table card-table usage-table">
            <thead><tr><th>{t('User')}</th>{sortHead('all','Total calls and share')}{USAGE_ENDPOINTS.map(e=><Fragment key={e}>{sortHead(e,e)}</Fragment>)}<th className="num mid-only">{t('Last day')}</th></tr></thead>
            <tbody>{pager.paged.map(row=>{const calls=callsOf(row,'all'),share=total?calls/total*100:0;return <tr key={row.user_id||row.username}>
              <td className="c-main"><div className="user-cell"><Avatar user={row}/><strong>{nameOf(row)}</strong></div></td>
              <td className="c-side"><div className="usage-share"><span>{calls.toLocaleString('en')}</span><div className="quota-track"><i className="quota-fill" style={{width:`${share}%`}}/></div><small>{Math.round(share)}%</small></div></td>
              {USAGE_ENDPOINTS.map(e=><UsageCell key={e} endpoint={e} calls={row.per[e].calls} units={row.per[e].units}/>)}
              <td className="num mid-only">{formatDay(row.last_day,language)}</td>
            </tr>})}</tbody>
          </table>
        </div>
        <Pagination total={pager.total} page={pager.page} onChange={pager.setPage}/>
      </>}
    </Panel>
  </div>
}
