import { useState } from 'react'
import { Button } from '../components/Button'
import { Plus, Trash2 } from '../icons'
import { api, jsonBody } from '../api'
import type { Passkey } from '../types'
import { toast } from '../components/Toasts'
import { useI18n } from '../i18n'
import { TextField } from '../components/Field'
import { useCheck } from '../hooks/useCheck'
import { need, needSecret } from '../lib/checks'
import { Panel } from '../components/Panel'
import { RowActions } from '../components/RowMenu'
import { ConfirmModal } from '../components/ConfirmModal'
import { LoadError } from '../components/LoadError'
import type { Resource } from '../hooks/useResource'
import { formatRecent } from '../lib/format'
import { createPasskey, type CreationOptions } from '../lib/passkey'
import { useEscape } from '../hooks/useEscape'

const MAX_PASSKEYS=10

// PasskeysPanel lists the passkeys that can sign in to the account.
export function PasskeysPanel({keys}:{keys:Resource<Passkey[]>}){
  const {t,language}=useI18n()
  const [adding,setAdding]=useState(false)
  const [pendingDelete,setPendingDelete]=useState<Passkey|null>(null)
  const [busy,setBusy]=useState(false)
  const remove=async()=>{
    if(!pendingDelete||busy)return
    setBusy(true)
    try{await api(`/api/v1/me/passkeys/${encodeURIComponent(pendingDelete.id)}`,{method:'DELETE'});setPendingDelete(null);keys.reload();toast.ok('Deleted')}
    catch(e){toast.error(e)}
    finally{setBusy(false)}
  }
  const list=keys.data||[]
  return <Panel title={t('Passkeys')} actions={<Button auto scale={.6} icon={<Plus/>} disabled={list.length>=MAX_PASSKEYS} onClick={()=>setAdding(true)}>{t('Add passkey')}</Button>}>
    <p className="settings-intro">{t('Sign in with your fingerprint, face or device PIN instead of a username and password. Up to {n} per account.',{n:MAX_PASSKEYS})}</p>
    {keys.error&&<LoadError error={keys.error} onRetry={keys.reload}/>}
    {keys.data&&<div className="data-table-wrap" role="region" tabIndex={0} aria-label={t('Passkeys')}>
      <table className="data-table fixed-table card-table passkey-table">
        <thead><tr><th>{t('Name')}</th><th>{t('Created at')}</th><th>{t('Last used')}</th><th/></tr></thead>
        <tbody>{list.length===0&&<tr>
          <td className="c-main">{t('No passkeys yet.')}</td><td/><td/><td/>
        </tr>}{list.map(key=><tr key={key.id}>
          <td className="c-main"><strong className="cut" title={key.name}>{key.name}</strong></td>
          <td className="c-meta" data-label={t('Created at')}>{formatRecent(key.created_at,language)}</td>
          <td className="c-side" data-label={t('Last used')}>{key.last_used_at?formatRecent(key.last_used_at,language):t('Never used')}</td>
          <td className="c-act"><RowActions items={[{label:t('Delete'),icon:<Trash2/>,danger:true,onAction:()=>{setPendingDelete(key)}}]}/></td>
        </tr>)}</tbody>
      </table>
    </div>}
    {adding&&<AddPasskeyModal onClose={()=>setAdding(false)} onAdded={()=>{setAdding(false);keys.reload();toast.ok('Passkey added')}}/>}
    {pendingDelete&&<ConfirmModal title={t('Delete passkey')} target={pendingDelete.name}
      text={t('It can no longer sign in to this account. You can also remove it from the password manager of your device.')}
      confirmLabel={t('Delete')} danger busy={busy}
      onCancel={()=>{if(!busy){setPendingDelete(null)}}} onConfirm={()=>void remove()}/>}
  </Panel>
}

// deviceName suggests a name the user will recognize later.
function deviceName(){
  const ua=navigator.userAgent
  return ['iPhone','iPad','Android','Windows','Mac','Linux'].find(name=>ua.includes(name))||''
}

function AddPasskeyModal({onClose,onAdded}:{onClose:()=>void;onAdded:()=>void}){
  const {t}=useI18n()
  const [name,setName]=useState(deviceName),[password,setPassword]=useState('')
  const [busy,setBusy]=useState(false),[error,setError]=useState('')
  useEscape(onClose,busy)
  const cancel=()=>{if(!busy)onClose()}
  const check=useCheck({name:need(t,t('Name'),name),password:needSecret(t,t('Current password'),password)})
  const submit=async(e:React.FormEvent)=>{
    e.preventDefault()
    if(busy||!check.ok())return
    setBusy(true);setError('')
    try{
      const options=await api<CreationOptions>('/api/v1/me/passkeys/options',{method:'POST',...jsonBody({password})})
      const credential=await createPasskey(options)
      await api('/api/v1/me/passkeys',{method:'POST',...jsonBody({name:name.trim(),credential})})
      onAdded()
    }catch(err){setError(t((err as Error).message));setBusy(false)}
  }
  return <div className="modal-backdrop" onClick={cancel}><form className="modal-card" role="dialog" aria-modal="true" aria-label={t('Add passkey')} onClick={e=>e.stopPropagation()} onSubmit={submit}>
    <h3>{t('Add passkey')}</h3>
    <p className="modal-text">{t('After you continue, follow the prompt of your browser or device.')}</p>
    <div className="modal-form">
      <TextField label={t('Name')} maxLength={64} value={name} onChange={setName} error={check.of('name')}/>
      <TextField secret autoFocus label={t('Current password')} autoComplete="current-password" value={password} onChange={setPassword} error={check.of('password')}/>
    </div>
    {error&&<p className="form-error" role="alert">{error}</p>}
    <div className="modal-actions"><Button auto scale={.8} onClick={cancel} disabled={busy}>{t('Cancel')}</Button><Button auto scale={.8} type="secondary" htmlType="submit" loading={busy}>{t('Continue')}</Button></div>
  </form></div>
}
