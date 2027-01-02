import { Trash2 } from '../icons'
import type { MaskedApiKey } from '../types'
import { useI18n } from '../i18n'
import { SettingRow } from './SettingRow'

export type ApiKeyName='embedding_api_key'|'reranker_api_key'|'enhancer_api_key'|'organizer_api_key'
// draft is text still in the add input; saving or testing counts it as added.
export type KeyEdit={remove:string[];add:string[];draft:string}
export type KeyEdits=Partial<Record<ApiKeyName,KeyEdit>>

const NO_EDIT:KeyEdit={remove:[],add:[],draft:''}
const splitKeys=(raw:string)=>raw.split(/[\s,]+/).filter(Boolean)
const merge=(keys:string[],raw:string)=>[...new Set([...keys,...splitKeys(raw)])]
const mask=(key:string)=>key.length<=12?'••••••••':`${key.slice(0,4)}••••••••${key.slice(-4)}`

export function keyEditsPayload(edits:KeyEdits){
  const out:Record<string,{remove:string[];add:string[]}>={}
  for(const [name,edit] of Object.entries(edits)){
    if(!edit)continue
    const add=merge(edit.add,edit.draft)
    if(add.length||edit.remove.length)out[name]={remove:edit.remove,add}
  }
  return out
}

// sameOrigin mirrors the server's rule: a stored key stays valid only while
// its service keeps scheme, host and port.
export function sameOrigin(a:string,b:string){
  if(a===b)return true
  try{return new URL(a.trim()).origin===new URL(b.trim()).origin}catch{return false}
}

// ApiKeysField lists a service's API keys, one masked row each; the server
// never returns a stored key. Adding and removing take effect when the
// configuration is saved. moved means the service address now points to
// another origin, where the stored keys are dropped.
export function ApiKeysField({stored=[],edit=NO_EDIT,moved,changed,note,onChange}:{stored?:MaskedApiKey[];edit?:KeyEdit;moved:boolean;changed:boolean;note?:string;onChange:(edit:KeyEdit)=>void}){
  const {t}=useI18n()
  const commit=(raw:string)=>onChange({...edit,add:merge(edit.add,raw),draft:''})
  const rows=stored.length+edit.add.length
  const added=merge(edit.add,edit.draft).length
  const total=(moved?0:stored.length-edit.remove.length)+added
  const hint=moved&&stored.length>0&&added===0?'The service address changed. Enter its API key again; stored keys are never sent to the new address. For a service without keys, enter any text.'
    :stored.length>0&&total===0?'After saving, this service has no key of its own.'
    :total>1?'Several keys take turns, one per request, to share the rate limits.':''
  return <SettingRow label={<>{t('API keys')}{total>1&&` · ${total}`}</>} hint={note} changed={changed}>
    <div className="key-list">
      {stored.map((row,i)=>{
        const removed=moved||edit.remove.includes(row.id)
        return <div key={row.id} className={`key-row${removed?' removed':''}`}>
          {rows>1&&<em>{i+1}</em>}
          <code>{row.masked}</code>
          {removed&&<span className="key-tag">{t(moved?'Not used at the new address':'Removed on save')}</span>}
          {!moved&&(removed?<button type="button" className="icon-toggle" onClick={()=>onChange({...edit,remove:edit.remove.filter(id=>id!==row.id)})}>{t('Undo')}</button>
            :<RemoveButton onClick={()=>onChange({...edit,remove:[...edit.remove,row.id]})}/>)}
        </div>
      })}
      {edit.add.map((key,i)=><div key={key} className="key-row">
        {rows>1&&<em>{stored.length+i+1}</em>}
        <code>{mask(key)}</code>
        <span className="key-tag">{t('Added on save')}</span>
        <RemoveButton onClick={()=>onChange({...edit,add:edit.add.filter(v=>v!==key)})}/>
      </div>)}
      <div className="key-add">
        <input value={edit.draft} autoComplete="off" spellCheck={false} aria-label={t('Paste an API key')}
          placeholder={t(rows?'Paste another key to add it':'Paste an API key')}
          onChange={e=>onChange({...edit,draft:e.target.value})}
          onPaste={e=>{if(!edit.draft){e.preventDefault();commit(e.clipboardData.getData('text'))}}}
          onKeyDown={e=>{if(e.key==='Enter'){e.preventDefault();commit(edit.draft)}}}/>
        {edit.draft.trim()&&<button type="button" className="icon-toggle" onClick={()=>commit(edit.draft)}>{t('Add')}</button>}
      </div>
    </div>
    {(hint||rows>0)&&<small className="setting-hint">{hint&&t(hint)} {t('Stored keys cannot be viewed again.')}</small>}
  </SettingRow>
}

function RemoveButton({onClick}:{onClick:()=>void}){
  const {t}=useI18n()
  return <button type="button" className="icon-toggle danger" aria-label={t('Remove key')} title={t('Remove key')} onClick={onClick}><Trash2 size={14}/></button>
}
