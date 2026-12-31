import { useState } from 'react'
import { Button, Loading } from '@geist-ui/core'
import { api, jsonBody } from '../api'
import type { QuotaPageSettings } from '../types'
import { useI18n } from '../i18n'
import { PageHeader } from '../components/PageHeader'
import { Panel } from '../components/Panel'
import { Setting } from '../components/Setting'
import { SettingRow } from '../components/SettingRow'
import { Segmented } from '../components/Segmented'
import { LoadError } from '../components/LoadError'
import { useResource } from '../hooks/useResource'

const PURGE_DAYS=[0,14,30,60,90]

// QuotaPage: teams adds what a team may store.
export function QuotaPage({teams}:{teams:boolean}){
  const {t}=useI18n()
  const loaded=useResource(()=>api<QuotaPageSettings>('/api/v1/admin/settings/quota'),[])
  const settings=loaded.data,setSettings=loaded.setData
  const [busy,setBusy]=useState(false)
  const [saved,setSaved]=useState(false)
  const [error,setError]=useState('')
  // An edit makes the last save outcome stale: drop the "saved" / error line.
  const update=<K extends keyof QuotaPageSettings>(key:K,value:QuotaPageSettings[K])=>{setSettings(current=>current?{...current,[key]:value}:current);setSaved(false);setError('')}
  const save=async()=>{
    if(!settings)return
    setBusy(true);setSaved(false);setError('')
    try{
      setSettings(await api<QuotaPageSettings>('/api/v1/admin/settings/quota',{method:'PATCH',...jsonBody(settings)}))
      setSaved(true)
    }catch(e){setError((e as Error).message)}
    finally{setBusy(false)}
  }
  if(!settings)return loaded.error?<LoadError error={loaded.error} onRetry={loaded.reload}/>:<Loading/>
  return <>
    <PageHeader title={t('Quota & rate limits')} description={t('Default quotas for regular users and per-minute rate limits for BCE endpoints.')}/>
    <Panel title={t('Default quotas')} sub={t('Applied to every non-admin user immediately.')}>
      <div className="settings-grid">
        <Setting label={t('Storage limit (MB)')}><input type="number" min="1" value={settings.storage_limit_mb} onChange={e=>update('storage_limit_mb',Number(e.target.value)||0)}/></Setting>
        <Setting label={t('Daily retrieval')}><input type="number" min="1" value={settings.daily_retrieval} onChange={e=>update('daily_retrieval',Number(e.target.value)||0)}/></Setting>
        <Setting label={t('Daily enhance')}><input type="number" min="1" value={settings.daily_enhance} onChange={e=>update('daily_enhance',Number(e.target.value)||0)}/></Setting>
        <Setting label={t('Daily upload')}><input type="number" min="1" value={settings.daily_upload} onChange={e=>update('daily_upload',Number(e.target.value)||0)}/></Setting>
      </div>
    </Panel>
    {teams&&<Panel title={t('Teams')} sub={t('What the cloud projects of one team may take. Settings › Teams can set another limit for a single team.')}>
      <div className="settings-grid">
        <Setting label={t('Storage per team (MB)')}><input type="number" min="1" value={settings.team_storage_mb} onChange={e=>update('team_storage_mb',Number(e.target.value)||0)}/></Setting>
      </div>
    </Panel>}
    <Panel title={t('Rate limits (per minute)')} sub={t('Requests beyond the limit receive an immediate rate-limit error.')}>
      <div className="settings-grid">
        <Setting label={t('Retrieval RPM')}><input type="number" min="1" value={settings.rpm_retrieval} onChange={e=>update('rpm_retrieval',Number(e.target.value)||0)}/></Setting>
        <Setting label={t('Upload RPM')}><input type="number" min="1" value={settings.rpm_upload} onChange={e=>update('rpm_upload',Number(e.target.value)||0)}/></Setting>
        <Setting label={t('Enhance RPM')}><input type="number" min="1" value={settings.rpm_enhance} onChange={e=>update('rpm_enhance',Number(e.target.value)||0)}/></Setting>
      </div>
    </Panel>
    <Panel title={t('New accounts')} flush>
      <SettingRow label={t('Auto-clean idle projects')} hint={t('The window a new account starts with. Existing accounts keep theirs, and every user can change it in Settings › Profile.')}>
        <Segmented large value={settings.default_auto_purge_days} label={t('Auto-clean idle projects')} onChange={days=>update('default_auto_purge_days',days)} options={PURGE_DAYS.map(d=>[d,d?t('{n} days',{n:d}):t('Off')] as const)}/>
      </SettingRow>
    </Panel>
    {error&&<p className="form-error">{t(error)}</p>}
    <div className="settings-actions">{saved&&<span>{t('Configuration saved')}</span>}<Button auto scale={.8} type="secondary" loading={busy} onClick={save}>{t('Save quotas')}</Button></div>
  </>
}
