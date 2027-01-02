import { useState } from 'react'
import { Loading } from '@geist-ui/core'
import { Button } from '../components/Button'
import { api, jsonBody } from '../api'
import type { QuotaPageSettings } from '../types'
import { toast } from '../components/Toasts'
import { useI18n } from '../i18n'
import { useCheck } from '../hooks/useCheck'
import { LIMIT_MAX, whole } from '../lib/checks'
import { PageHeader } from '../components/PageHeader'
import { Panel } from '../components/Panel'
import { Setting } from '../components/Setting'
import { SettingRow } from '../components/SettingRow'
import { Segmented } from '../components/Segmented'
import { LoadError } from '../components/LoadError'
import { useResource } from '../hooks/useResource'

const PURGE_DAYS=[0,14,30,60,90]
type Limit=Exclude<keyof QuotaPageSettings,'default_auto_purge_days'>
const DEFAULTS:readonly (readonly [Limit,string,number])[]=[['storage_limit_mb','Storage limit (MB)',LIMIT_MAX.storage],['daily_retrieval','Daily retrieval',LIMIT_MAX.daily],['daily_enhance','Daily enhance',LIMIT_MAX.daily],['daily_upload','Daily upload',LIMIT_MAX.daily]]
const TEAM:typeof DEFAULTS=[['team_storage_mb','Storage per team (MB)',LIMIT_MAX.storage]]
const RATES:typeof DEFAULTS=[['rpm_retrieval','Retrieval RPM',LIMIT_MAX.rpm],['rpm_upload','Upload RPM',LIMIT_MAX.rpm],['rpm_enhance','Enhance RPM',LIMIT_MAX.rpm]]

// QuotaPage: teams adds what a team may store.
export function QuotaPage({teams}:{teams:boolean}){
  const {t}=useI18n()
  const loaded=useResource(()=>api<QuotaPageSettings>('/api/v1/admin/settings/quota'),[])
  const settings=loaded.data,setSettings=loaded.setData
  const [busy,setBusy]=useState(false)
  const update=<K extends keyof QuotaPageSettings>(key:K,value:QuotaPageSettings[K])=>{setSettings(current=>current?{...current,[key]:value}:current)}
  const check=useCheck(settings?Object.fromEntries([...DEFAULTS,...(teams?TEAM:[]),...RATES].map(([key,label,max])=>[key,whole(t,t(label),settings[key]||'',1,max)])):{})
  const save=async()=>{
    if(busy||!settings||!check.ok())return
    setBusy(true)
    try{
      setSettings(await api<QuotaPageSettings>('/api/v1/admin/settings/quota',{method:'PATCH',...jsonBody(settings)}))
      toast.ok('Configuration saved')
    }catch(e){toast.error(e)}
    finally{setBusy(false)}
  }
  if(!settings)return loaded.error?<LoadError error={loaded.error} onRetry={loaded.reload}/>:<Loading/>
  const fields=(list:typeof DEFAULTS)=><div className="settings-grid">{list.map(([key,label,max])=><Setting key={key} label={t(label)} error={check.of(key)}>
    <input type="number" min="1" max={max} aria-invalid={!!check.of(key)||undefined} value={settings[key]||''} onChange={e=>update(key,Number(e.target.value)||0)}/></Setting>)}</div>
  return <>
    <PageHeader title={t('Quota & rate limits')} description={t('Default quotas for regular users and per-minute rate limits for BCE endpoints.')}/>
    <Panel title={t('Default quotas')} sub={t('Applied to every non-admin user immediately.')}>
      {fields(DEFAULTS)}
    </Panel>
    {teams&&<Panel title={t('Teams')} sub={t('What the cloud projects of one team may take. Settings › Team management can set another limit for a single team.')}>
      {fields(TEAM)}
    </Panel>}
    <Panel title={t('Rate limits (per minute)')} sub={t('Requests beyond the limit receive an immediate rate-limit error.')}>
      {fields(RATES)}
    </Panel>
    <Panel title={t('New accounts')} flush>
      <SettingRow label={t('Auto-clean idle projects')} hint={t('The window a new account starts with. Existing accounts keep theirs, and every user can change it in Settings › Profile.')}>
        <Segmented large value={settings.default_auto_purge_days} label={t('Auto-clean idle projects')} onChange={days=>update('default_auto_purge_days',days)} options={PURGE_DAYS.map(d=>[d,d?t('{n} days',{n:d}):t('Off')] as const)}/>
      </SettingRow>
    </Panel>
    <div className="settings-actions"><Button auto scale={.8} type="secondary" loading={busy} onClick={save}>{t('Save quotas')}</Button></div>
  </>
}
