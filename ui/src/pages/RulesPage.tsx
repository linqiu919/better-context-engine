import { useMemo, useState } from 'react'
import { BookOpen } from '../icons'
import { Loading } from '@geist-ui/core'
import { Button } from '../components/Button'
import { api } from '../api'
import type { RuleList, RuleSource, Team } from '../types'
import { useI18n } from '../i18n'
import { importPath } from '../nav'
import { Empty } from '../components/Empty'
import { LoadError } from '../components/LoadError'
import { PageHeader } from '../components/PageHeader'
import { RulesBoard } from '../components/RulesBoard'
import { SearchBox } from '../components/SearchBox'
import { useResource, waiting, type Resource } from '../hooks/useResource'
import { ofSpace } from '../lib/rules'

// RulesPage holds the development rules that count in the open space: the
// company's, those of teams and their projects, and the user's own.
export function RulesPage({rules,team,refresh,onNavigate}:{rules:Resource<RuleList>;team?:Team;refresh:number;onNavigate:(path:string)=>void}){
  const {t,language}=useI18n()
  const [creating,setCreating]=useState(false),[query,setQuery]=useState('')
  const sources=useResource(()=>api<{changed:RuleSource[]}>('/api/v1/rules/sources').then(v=>v.changed),[refresh])
  const list=rules.data
  const shown=useMemo(()=>list?list.rules.filter(r=>ofSpace(r,team?.id)):[],[list,team?.id])
  const header=<PageHeader title={t('Rules')} actions={<>{shown.length>0&&<SearchBox label={t('Search rules')} value={query} onChange={setQuery}/>}<Button auto scale={.7} onClick={()=>onNavigate(importPath())}>{t('Import')}</Button><Button auto scale={.7} type="secondary" onClick={()=>setCreating(true)}>{t('New rule')}</Button></>}/>
  if(!list)return <>{header}{rules.error?<LoadError error={rules.error} onRetry={rules.reload}/>:<Loading/>}</>
  if(waiting(sources))return <>{header}<Loading/></>
  return <>
    {header}
    {sources.data?.filter(s=>ofSpace(s,team?.id)).map(s=><div key={s.id} className="idle-bar"><i className="status-dot warn"/><p><strong>{t('{file} of {project} has changed.',{file:s.path,project:s.project})}</strong>{language==='en'&&' '}{t('The rules imported from it may be out of date.')}</p>
      <div><Button auto scale={.7} onClick={()=>onNavigate(importPath(s.ref,s.path))}>{t('Check again')}</Button></div></div>)}
    {shown.length||creating?<RulesBoard list={list} rules={shown} teamID={team?.id} query={query} creating={creating} onCreating={setCreating} onChanged={rules.reload}/>
    :<><Empty icon={BookOpen} title={t('No rules yet.')} text={t('Agents get the rules that fit their task before they write code. Import your guidelines, or write the first rule.')}/>
      <div className="center-action"><Button auto scale={.7} onClick={()=>onNavigate(importPath())}>{t('Import guidelines')}</Button></div></>}
  </>
}
