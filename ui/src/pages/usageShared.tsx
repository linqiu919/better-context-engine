import { useState } from 'react'
import { Activity } from '../icons'
import { Bar, BarChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import type { BceUsageDay } from '../types'
import { useI18n } from '../i18n'
import { Panel } from '../components/Panel'
import { Segmented } from '../components/Segmented'
import { chartPx, chartXAxis, chartAxis, chartTooltip } from '../components/chartTheme'
import { compact } from '../lib/format'

// MCP usage, shared by the overview and both usage pages. Each endpoint keeps
// one chart color everywhere it appears.
export const USAGE_ENDPOINTS=['retrieval','upload','enhance'] as const
export type UsageEndpoint=typeof USAGE_ENDPOINTS[number]
export type UsageFilter='all'|UsageEndpoint
type Measure='calls'|'units'
export const usageColor:Record<UsageEndpoint,string>={retrieval:'var(--c1)',upload:'var(--c2)',enhance:'var(--c3)'}
export const usageUnit:Record<UsageEndpoint,string>={retrieval:'Tokens',upload:'Blobs',enhance:'Tokens'}
export type UsageDay={day:number;calls:Record<UsageEndpoint,number>;units:Record<UsageEndpoint,number>}

// usageDays lists every calendar day of the window, oldest first, so quiet
// days show as gaps instead of collapsing the axis. Days are plain calendar
// days on the server's Beijing-time boundary: today is taken in UTC+8, then
// every day is kept as a UTC-midnight epoch and labeled in UTC, so no browser
// zone can shift a bar by a day.
export function usageDays(daily:BceUsageDay[],days:number):UsageDay[]{
  const zero=():Record<UsageEndpoint,number>=>({retrieval:0,upload:0,enhance:0})
  const byDay=new Map<string,UsageDay>()
  const today=new Date(Date.now()+8*3600000);const base=Date.UTC(today.getUTCFullYear(),today.getUTCMonth(),today.getUTCDate())
  for(let i=days-1;i>=0;i--){const day=base-i*86400000;byDay.set(new Date(day).toISOString().slice(0,10),{day,calls:zero(),units:zero()})}
  for(const row of daily){
    const slot=byDay.get(row.day.slice(0,10)),e=row.endpoint as UsageEndpoint
    if(slot&&USAGE_ENDPOINTS.includes(e)){slot.calls[e]+=row.calls;slot.units[e]+=row.units}
  }
  return [...byDay.values()]
}
export const usageTotal=(rows:UsageDay[],of:UsageFilter,measure:Measure='calls')=>rows.reduce((sum,r)=>sum+(of==='all'?USAGE_ENDPOINTS.reduce((s,e)=>s+r[measure][e],0):r[measure][of]),0)

// useUsageChange words the change against the window right before; it is empty
// when that window had no calls to compare with.
export function useUsageChange(){
  const {t}=useI18n()
  return (now:number,before:number,days:number)=>{
    if(!before)return ''
    const p=Math.round((now-before)/before*100)
    return t('{p} vs previous {n} days',{p:`${p>0?'+':p<0?'−':''}${Math.abs(p)}%`,n:days})
  }
}
export function RangeSwitch({days,onChange}:{days:number;onChange:(d:number)=>void}){
  const {t}=useI18n()
  return <Segmented large value={days} onChange={onChange} label={t('Usage window')} options={[7,30,90].map(d=>[d,t(`${d}d`)] as const)}/>
}

// StackSegment draws one block of a stacked bar: a hairline gap above every
// block but the last, which carries the rounded top.
function StackSegment({x=0,y=0,width=0,height=0,fill,top}:{x?:number;y?:number;width?:number;height?:number;fill?:string;top:boolean}){
  if(height<=0||width<=0)return <g/>
  const gap=top?0:Math.min(2,height/2),r=top?Math.min(4,width/2,height):0
  const y0=y+gap,bottom=y+height
  return <path fill={fill} d={`M${x} ${bottom}V${y0+r}Q${x} ${y0} ${x+r} ${y0}H${x+width-r}Q${x+width} ${y0} ${x+width} ${y0+r}V${bottom}Z`}/>
}
export function UsageTrend({rows,only='all',measure='calls',endpoints=USAGE_ENDPOINTS}:{rows:UsageDay[];only?:UsageFilter;measure?:Measure;endpoints?:readonly UsageEndpoint[]}){
  const {t,language}=useI18n()
  const label=(v:number)=>new Intl.DateTimeFormat(language==='zh'?'zh-CN':'en',{month:'short',day:'2-digit',timeZone:'UTC'}).format(v)
  // Up to 14 days are all named; a narrow card gives the month only once.
  const [width,setWidth]=useState(0)
  const all=rows.length<=14,brief=all&&width<rows.length*chartPx(36)+chartPx(54)
  const tick=(v:number,i:number)=>{const d=new Date(v),day=d.getUTCDate();return brief&&i>0&&day>1?`${day}`:`${d.getUTCMonth()+1}/${day}`}
  const shown=endpoints.filter(e=>only==='all'||e===only)
  return <div className="usage-chart">
    <div className="chart-area">
      {usageTotal(rows,only,measure)===0?<div className="chart-empty">{t('No calls in this period.')}</div>:
      <ResponsiveContainer width="100%" height="100%" onResize={setWidth}>
        <BarChart data={rows} margin={{top:10,right:chartPx(14),left:0,bottom:0}} barCategoryGap="28%">
          <CartesianGrid stroke="currentColor" strokeOpacity={.07} vertical={false}/>
          <XAxis dataKey="day" tickFormatter={tick} interval={all?0:undefined} minTickGap={6} {...chartXAxis()}/>
          <YAxis allowDecimals={false} tickFormatter={v=>compact(Number(v))} width={chartPx(40)} {...chartAxis}/>
          <Tooltip formatter={(v,name)=>[Number(v).toLocaleString('en'),name]} labelFormatter={v=>label(Number(v))} cursor={{fill:'var(--surface-2)',opacity:.6}} {...chartTooltip}/>
          {shown.map((e,i)=><Bar key={e} name={t(e)} dataKey={(r:UsageDay)=>r[measure][e]} stackId="usage" fill={usageColor[e]} isAnimationActive={false} maxBarSize={chartPx(24)}
            shape={(p:{x?:number;y?:number;width?:number;height?:number;payload?:UsageDay})=><StackSegment x={p.x} y={p.y} width={p.width} height={p.height} fill={usageColor[e]} top={!shown.slice(i+1).some(o=>(p.payload?.[measure][o]||0)>0)}/>}/>)}
        </BarChart>
      </ResponsiveContainer>}
    </div>
    {only==='all'&&<div className="usage-legend">{endpoints.map(e=><span key={e}><i className="usage-dot" style={{background:usageColor[e]}}/>{t(e)}</span>)}</div>}
  </div>
}

// UsageSummary is the top of both usage pages: four cards that also filter the
// daily chart below them. daily covers twice the window, so each card can
// compare with the one before.
export function UsageSummary({daily,days,note}:{daily:BceUsageDay[];days:number;note:string}){
  const {t}=useI18n()
  const change=useUsageChange()
  const [only,setOnly]=useState<UsageFilter>('all')
  const [measure,setMeasure]=useState<Measure>('calls')
  const all=usageDays(daily,days*2),before=all.slice(0,days),rows=all.slice(days)
  const card=(of:UsageFilter)=><button key={of} type="button" className="kpi" aria-pressed={only===of} onClick={()=>{setOnly(of);setMeasure('calls')}}>
    <span>{of!=='all'&&<i className="usage-dot" style={{background:usageColor[of]}}/>}{t(of==='all'?'Total calls':of)}</span>
    <strong>{usageTotal(rows,of).toLocaleString('en')}</strong>
    <small>{of==='all'?note:`${compact(usageTotal(rows,of,'units'))} ${t(usageUnit[of])}`}</small>
    <small>{change(usageTotal(rows,of),usageTotal(before,of),days)}</small>
  </button>
  return <>
    <div className="kpi-row">{card('all')}{USAGE_ENDPOINTS.map(card)}</div>
    <Panel title={t(only==='all'?'Daily calls':`Daily ${only}`)} icon={Activity} info={t('Select a card above to filter by type.')}
      actions={only!=='all'&&<Segmented value={measure} onChange={setMeasure} label={t('Measure')} options={[['calls',t('Calls')],['units',t(usageUnit[only])]] as const}/>}>
      <UsageTrend rows={rows} only={only} measure={measure}/>
    </Panel>
  </>
}
// UsageCell is a table cell with the calls and, under them, the volume.
export function UsageCell({endpoint,calls,units}:{endpoint:UsageEndpoint;calls:number;units:number}){
  const {t}=useI18n()
  return <td className="num c-use" data-label={t(endpoint)}>{calls.toLocaleString('en')}<small>{compact(units)} {t(usageUnit[endpoint])}</small></td>
}
