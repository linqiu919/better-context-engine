import { useState } from 'react'
import { Loading } from '@geist-ui/core'
import { Button } from '../components/Button'
import { BarChart } from '../icons'
import { api } from '../api'
import type { BceUsageDay } from '../types'
import { useI18n } from '../i18n'
import { PageHeader } from '../components/PageHeader'
import { Panel } from '../components/Panel'
import { Empty } from '../components/Empty'
import { formatDay } from '../lib/format'
import { useResource } from '../hooks/useResource'
import { LoadError } from '../components/LoadError'
import { RangeSwitch, USAGE_ENDPOINTS, UsageCell, UsageSummary, usageDays, usageTotal } from './usageShared'

const FIRST_DAYS=7

// McpUsagePage shows the caller's own calls; ready holds it back until what it
// shows below them (children) has loaded too.
export function McpUsagePage({ready,children}:{ready:boolean;children:React.ReactNode}){
  const {t,language}=useI18n()
  const [days,setDays]=useState(7)
  const [showAll,setShowAll]=useState(false)
  // The loaded window travels with its rows: while a range switch is in
  // flight the chart keeps the old rows on the old axis instead of drawing
  // them on the new one, and a late response for an earlier pick is dropped.
  // Twice the window is loaded, to compare with the one before.
  const usage=useResource(()=>api<{daily:BceUsageDay[]}>(`/api/v1/me/ace-usage?days=${days*2}`).then(v=>({days,daily:v.daily||[]})),[days])
  if(!usage.data&&usage.error)return <LoadError error={usage.error} onRetry={usage.reload}/>
  if(!usage.data||!ready)return <Loading/>
  const {daily,days:shown}=usage.data
  const rows=usageDays(daily,shown).reverse()
  const listed=showAll?rows:rows.slice(0,FIRST_DAYS)
  return <div className="page-stack">
    <PageHeader title={t('MCP usage')} actions={<RangeSwitch days={days} onChange={d=>{setDays(d);setShowAll(false)}}/>}/>
    {usage.error&&<LoadError error={usage.error} onRetry={usage.reload}/>}
    {usageTotal(rows,'all')===0?<Panel title={t('Daily calls')} flush><Empty icon={BarChart} title={t('No MCP traffic yet.')} text={t('Connect your MCP client and run a search to see usage here.')}/></Panel>:<>
      <UsageSummary daily={daily} days={shown} note={t('{n} active days',{n:rows.filter(r=>usageTotal([r],'all')>0).length})}/>
      <Panel title={t('Daily details')} flush>
        <div className="data-table-wrap" role="region" tabIndex={0} aria-label={t('Daily details')}>
          <table className="data-table card-table usage-table">
            <thead><tr><th>{t('Date')}</th><th className="num">{t('Total calls')}</th>{USAGE_ENDPOINTS.map(e=><th key={e} className="num">{t(e)}</th>)}</tr></thead>
            <tbody>{listed.map(r=><tr key={r.day} className={usageTotal([r],'all')?undefined:'row-none'}>
              <td className="c-main">{formatDay(new Date(r.day).toISOString(),language)}</td>
              <td className="num c-side" data-label={t('Total calls')}>{usageTotal([r],'all').toLocaleString('en')}</td>
              {USAGE_ENDPOINTS.map(e=><UsageCell key={e} endpoint={e} calls={r.calls[e]} units={r.units[e]}/>)}
            </tr>)}</tbody>
          </table>
        </div>
        {listed.length<rows.length&&<div className="panel-foot"><Button auto scale={.7} onClick={()=>setShowAll(true)}>{t('Show all')}</Button></div>}
      </Panel>
    </>}
    <div className="page-stack usage-more">{children}</div>
  </div>
}
