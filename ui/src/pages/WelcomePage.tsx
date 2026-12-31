import { useState } from 'react'
import { Button } from '@geist-ui/core'
import { api, jsonBody } from '../api'
import { Check, User, Users } from '../icons'
import type { User as Account } from '../types'
import { useI18n } from '../i18n'
import { Toggle } from '../components/SettingRow'
import { SETTINGS_PATH } from './ModelLogModal'

const MODES=[
  ['personal',User,'Personal','For your own code, with a simpler console'],
  ['team',Users,'Team or company','Share code indexes with colleagues'],
] as const

// WelcomePage asks the administrator of a new deployment how it will be used,
// and whether what models receive and answer is stored for review.
export function WelcomePage({user,onDone}:{user:Account;onDone:()=>void}){
  const {t}=useI18n()
  const [mode,setMode]=useState<'personal'|'team'>('personal')
  const [content,setContent]=useState(true)
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  const save=async()=>{
    setBusy(true);setError('')
    try{
      await api(SETTINGS_PATH,{method:'PATCH',...jsonBody({content,viewers:content?[user.id]:[]})})
      await api('/api/v1/admin/settings/system',{method:'PATCH',...jsonBody({usage_mode:mode})})
      onDone()
    }
    catch(e){setError(t((e as Error).message));setBusy(false)}
  }
  return <div className="welcome"><div>
    <h1>{t('How will you use BCE?')}</h1>
    <p>{t('You can change this at any time; your data is not affected.')}</p>
    <div role="radiogroup" aria-label={t('How will you use BCE?')}>{MODES.map(([key,Mark,label,text])=>
      <button key={key} type="button" role="radio" aria-checked={mode===key} onClick={()=>setMode(key)}><Mark size={20}/><span><strong>{t(label)}</strong><small>{t(text)}</small></span>{mode===key&&<Check size={18}/>}</button>)}</div>
    <div className="welcome-option"><div><strong>{t('Record what is sent to models')}</strong><small>{t('Kept for 30 days for review. Only you can view it at first.')}</small></div><Toggle label={t('Record what is sent to models')} checked={content} disabled={busy} onChange={setContent}/></div>
    {error&&<p className="form-error">{error}</p>}
    <Button width="100%" type="secondary" loading={busy} onClick={()=>void save()}>{t('Continue')}</Button>
  </div></div>
}
