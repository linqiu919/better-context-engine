import { useState } from 'react'
import { Button } from '../components/Button'
import { api, jsonBody } from '../api'
import type { ModelLogSettings, User } from '../types'
import { useI18n } from '../i18n'
import { useCheck } from '../hooks/useCheck'
import { SettingRow, Toggle } from '../components/SettingRow'
import { bytes, formatRecent } from '../lib/format'
import { useEscape } from '../hooks/useEscape'

export const SETTINGS_PATH='/api/v1/admin/settings/model-log'
const MAX_DAYS=3650

// ModelLogModal decides what the model call log keeps, for how long, and which
// administrators may view the requests and answers.
export function ModelLogModal({settings,admins,onClose,onSaved}:{settings:ModelLogSettings;admins:User[];onClose:()=>void;onSaved:(next:ModelLogSettings)=>void}){
  const {t,language}=useI18n()
  const [content,setContent]=useState(settings.content)
  const [fullCode,setFullCode]=useState(settings.full_code)
  const [days,setDays]=useState(String(settings.days))
  const [contentDays,setContentDays]=useState(String(settings.content_days))
  const [viewers,setViewers]=useState(()=>settings.viewers.map(v=>v.id))
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  // What is stored already stays viewable until it expires.
  const kept=content||settings.usage.content_bytes>0
  const cancel=()=>{if(!busy)onClose()}
  useEscape(onClose,busy)
  const keep=Number(days),keepContent=kept?Number(contentDays):Math.min(keep,settings.content_days)
  const wrong=(text:string)=>!(Number.isInteger(Number(text))&&Number(text)>=1&&Number(text)<=MAX_DAYS)&&t('Enter whole days between 1 and {n}.',{n:MAX_DAYS})
  const check=useCheck({days:wrong(days),content:kept&&(wrong(contentDays)||keepContent>keep&&t('Content cannot be kept longer than the basic records.'))})
  const submit=async(e:React.FormEvent)=>{
    e.preventDefault()
    if(busy||!check.ok())return
    setBusy(true);setError('')
    try{onSaved(await api<ModelLogSettings>(SETTINGS_PATH,{method:'PATCH',...jsonBody({content,full_code:fullCode,days:keep,content_days:keepContent,viewers:viewers.filter(id=>admins.some(a=>a.id===id))})}))}
    catch(err){setError(t((err as Error).message));setBusy(false)}
  }
  const number=(key:string,label:string,value:string,set:(v:string)=>void)=><div className="days-field"><input className="setting-input" type="number" min={1} max={MAX_DAYS} aria-label={label} aria-invalid={!!check.of(key)||undefined} value={value} disabled={busy} onChange={e=>{set(e.target.value);setError('')}}/>{t('days')}</div>
  const {call_bytes,content_bytes,oldest}=settings.usage
  return <div className="modal-backdrop" onClick={cancel}><form className="modal-card log-modal" role="dialog" aria-modal="true" aria-label={t('Log settings')} onClick={e=>e.stopPropagation()} noValidate onSubmit={submit}>
    <h3>{t('Log settings')}</h3>
    <div className="log-modal-body">
      <SettingRow inline label={t('Keep basic records for')} error={check.of('days')} hint={t('Older ones are deleted, also after shortening this.')}>{number('days',t('Keep basic records for'),days,setDays)}</SettingRow>
      <SettingRow inline label={t('Store requests and answers')} hint={t('Encrypted, with suspected secrets hidden.')}><Toggle label={t('Store requests and answers')} checked={content} disabled={busy} onChange={setContent}/></SettingRow>
      {content&&<SettingRow inline label={t('Store code in full')} hint={t('Otherwise only the file, lines and fingerprint. Takes far more space.')}><Toggle label={t('Store code in full')} checked={fullCode} disabled={busy} onChange={setFullCode}/></SettingRow>}
      {kept&&<>
        <SettingRow inline label={t('Keep content for')} error={check.of('content')}>{number('content',t('Keep content for'),contentDays,setContentDays)}</SettingRow>
        <SettingRow label={t('Who may view content')} hint={t('Every view is recorded in the activity log.')}>
          <ul className="idle-list">{admins.map(a=><li key={a.id}><label><input type="checkbox" checked={viewers.includes(a.id)} disabled={busy} onChange={()=>setViewers(cur=>cur.includes(a.id)?cur.filter(id=>id!==a.id):[...cur,a.id])}/><span><strong>{a.username}</strong></span></label></li>)}</ul>
        </SettingRow>
      </>}
    </div>
    {error&&<p className="form-error">{error}</p>}
    <div className="modal-actions"><small>{t('Using {size}, of which content {content}.',{size:bytes(call_bytes+content_bytes),content:bytes(content_bytes)})}{oldest&&<> {t('Oldest record: {time}.',{time:formatRecent(oldest,language)})}</>}</small>
      <Button auto scale={.8} onClick={cancel} disabled={busy}>{t('Cancel')}</Button><Button auto scale={.8} type="secondary" htmlType="submit" loading={busy}>{t('Save')}</Button></div>
  </form></div>
}
