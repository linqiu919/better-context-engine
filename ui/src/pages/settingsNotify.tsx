import { useEffect, useState } from 'react'
import { Button, Loading, Select } from '@geist-ui/core'
import { Bell, Send } from '@geist-ui/icons'
import { api, jsonBody } from '../api'
import type { NotifyChannel, NotifySettings, NotifyTest, NotifyType } from '../types'
import { useI18n } from '../i18n'
import { Panel } from '../components/Panel'
import { SettingRow, Toggle } from '../components/SettingRow'
import { ConfirmModal } from '../components/ConfirmModal'
import { Empty } from '../components/Empty'
import { LoadError } from '../components/LoadError'
import { useResource } from '../hooks/useResource'

const PATH='/api/v1/admin/settings/notifications'
// In hours, as the server knows them (notify.go).
const INTERVALS=[1,6,12,24,72,168,720]

type Field={key:string;label:string;required?:boolean;secret?:boolean;placeholder?:string;hint?:string}
const WEBHOOK:Field={key:'webhook',label:'Webhook URL',required:true,secret:true}
const KEYWORD='If the bot’s security setting is a custom keyword, add the keyword BCE.'
// The fields of each channel type, as the server knows them (notify.go).
const TYPES:Record<NotifyType,{label:string;fields:Field[];note?:string}>={
  bark:{label:'Bark',fields:[
    {key:'device_key',label:'Device key',required:true,secret:true,hint:'The part after the server address in the push URL shown by the Bark app.'},
    {key:'server',label:'Server address',placeholder:'https://api.day.app',hint:'Fill in only when you host the Bark server yourself.'}]},
  pushplus:{label:'PushPlus',fields:[
    {key:'token',label:'Token',required:true,secret:true},
    {key:'topic',label:'Topic code',hint:'Sends to everyone in the topic. Leave blank to send only to yourself.'}]},
  serverchan:{label:'ServerChan',fields:[
    {key:'sendkey',label:'SendKey',required:true,secret:true,hint:'Turbo, ServerChan 3 and Max keys all work; the version is recognized from the key.'}]},
  telegram:{label:'Telegram Bot',note:'Send the bot a message or add it to the group first, or it cannot write to you.',fields:[
    {key:'bot_token',label:'Bot token',required:true,secret:true},
    {key:'chat_id',label:'Chat ID',required:true,placeholder:'123456789',hint:'ID of a person, group or channel.'},
    {key:'server',label:'API address',placeholder:'https://api.telegram.org',hint:'Fill in a proxy address when this server cannot reach Telegram directly.'}]},
  wecom:{label:'WeCom group bot',fields:[{...WEBHOOK,placeholder:'https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=…'}]},
  dingtalk:{label:'DingTalk group bot',note:KEYWORD,fields:[{...WEBHOOK,placeholder:'https://oapi.dingtalk.com/robot/send?access_token=…'},
    {key:'secret',label:'Signing secret',secret:true,hint:'Fill in only when signing is turned on for the bot.'}]},
  feishu:{label:'Feishu group bot',note:KEYWORD,fields:[{...WEBHOOK,placeholder:'https://open.feishu.cn/open-apis/bot/v2/hook/…'},
    {key:'secret',label:'Signing secret',secret:true,hint:'Fill in only when signing is turned on for the bot.'}]},
  webhook:{label:'Custom webhook',fields:[{...WEBHOOK,placeholder:'https://',hint:'Receives a POST request with the JSON fields title and content.'}]},
}
const TYPE_KEYS=Object.keys(TYPES) as NotifyType[]

// NotifyPanels manages where alerts about exhausted model accounts go. Every
// change here is saved on its own, outside the page's save bar.
export function NotifyPanels(){
  const {t}=useI18n()
  const list=useResource(()=>api<NotifySettings>(PATH),[])
  const [busy,setBusy]=useState('')
  const [notice,setNotice]=useState('')
  const [error,setError]=useState('')
  const [editing,setEditing]=useState<NotifyChannel|'new'|null>(null)
  const [deleting,setDeleting]=useState<NotifyChannel|null>(null)
  useEffect(()=>{if(!notice)return;const timer=window.setTimeout(()=>setNotice(''),4000);return()=>window.clearTimeout(timer)},[notice])
  const title=(c:NotifyChannel)=>c.name||t(TYPES[c.type].label)
  // run does one request at a time and shows its outcome above the table.
  const run=async(key:string,action:()=>Promise<void>)=>{
    if(busy)return
    setBusy(key);setError('');setNotice('')
    try{await action()}catch(e){setError(t((e as Error).message))}
    finally{setBusy('')}
  }
  const patch=(key:string,path:string,body:unknown)=>run(key,async()=>list.setData(await api<NotifySettings>(path,{method:'PATCH',...jsonBody(body)})))
  const test=(c:NotifyChannel)=>run(`test-${c.id}`,async()=>{
    const result=await api<NotifyTest>(`${PATH}/test`,{method:'POST',...jsonBody({id:c.id,type:c.type})})
    if(result.ok)setNotice(t('Test message sent to {name}',{name:title(c)}))
    else setError(t('Could not send to {name}: {reason}',{name:title(c),reason:result.detail||''}))
  })
  const remove=()=>run('delete',async()=>{
    list.setData(await api<NotifySettings>(`${PATH}/channels/${deleting!.id}`,{method:'DELETE'}))
    setDeleting(null)
  })

  if(!list.data)return list.error?<LoadError error={list.error} onRetry={list.reload}/>:<Loading/>
  const {channels,interval_hours:interval}=list.data
  return <>
    <Panel title={t('Low balance alerts')} icon={Bell} sub={t('When a model service refuses a request because its account is out of balance, all enabled channels are notified.')} flush>
      <SettingRow label={t('Repeat interval')} hint={t('While the problem remains, the same service and key are reported once per interval. A new shortage after topping up is reported again.')}>
        <Select width="100%" value={String(interval)} aria-label={t('Repeat interval')} disabled={!!busy} onChange={hours=>void patch('interval',PATH,{interval_hours:Number(hours)})}>
          {INTERVALS.map(h=><Select.Option key={h} value={String(h)}>{h<24?t(h===1?'{n} hour':'{n} hours',{n:h}):t(h===24?'{n} day':'{n} days',{n:h/24})}</Select.Option>)}
        </Select>
      </SettingRow>
    </Panel>
    <Panel title={t('Notification channels')} icon={Send} sub={t('Nothing is sent until a channel is added. Changes take effect immediately.')} flush
      actions={<>{notice&&<span className="test-passed" role="status">{notice}</span>}<Button auto scale={.7} type="secondary" onClick={()=>setEditing('new')}>{t('Add channel')}</Button></>}>
      {error&&!deleting&&<div className="mc-test"><p className="form-error" role="alert">{error}</p></div>}
      {channels.length===0?<Empty title={t('No notification channels yet')} text={t('Bark, PushPlus, ServerChan, Telegram, WeCom, DingTalk, Feishu and custom webhooks are supported.')}/>:
        <div className="data-table-wrap" role="region" tabIndex={0} aria-label={t('Notification channels')}>
          <table className="data-table fixed-table card-table notify-table">
            <thead><tr><th>{t('Channel')}</th><th>{t('Destination')}</th><th>{t('Enabled')}</th><th className="num">{t('Action')}</th></tr></thead>
            <tbody>{channels.map(c=><tr key={c.id}>
              <td className="c-main"><div className="cell-line"><strong title={title(c)}>{title(c)}</strong>{c.name&&<small>{t(TYPES[c.type].label)}</small>}</div></td>
              <td className="c-meta" title={c.target}><code>{c.target}</code></td>
              <td className="c-side"><Toggle label={t('Enable {name}',{name:title(c)})} checked={c.enabled} disabled={!!busy} onChange={enabled=>void patch(`toggle-${c.id}`,`${PATH}/channels/${c.id}`,{enabled})}/></td>
              <td className="c-act num"><div className="text-actions">
                <button type="button" className="text-link" disabled={!!busy} onClick={()=>void test(c)}>{t(busy===`test-${c.id}`?'Sending…':'Test')}</button>
                <button type="button" className="text-link" onClick={()=>setEditing(c)}>{t('Edit')}</button>
                <button type="button" className="text-link danger" onClick={()=>{setError('');setDeleting(c)}}>{t('Delete')}</button>
              </div></td>
            </tr>)}</tbody>
          </table>
        </div>}
    </Panel>
    {editing&&<ChannelModal channel={editing==='new'?null:editing} onClose={()=>setEditing(null)} onSaved={next=>{list.setData(next);setEditing(null);setError('');setNotice(t('Saved'))}}/>}
    {deleting&&<ConfirmModal title={t('Delete notification channel')} target={title(deleting)} text={t('Alerts are no longer sent to this channel.')}
      confirmLabel={t('Delete')} danger busy={busy==='delete'} error={error} onCancel={()=>{setDeleting(null);setError('')}} onConfirm={()=>void remove()}/>}
  </>
}

// ChannelModal adds a channel or edits one. Stored secrets are never sent to
// the browser, so an empty secret field means "keep it".
function ChannelModal({channel,onClose,onSaved}:{channel:NotifyChannel|null;onClose:()=>void;onSaved:(next:NotifySettings)=>void}){
  const {t}=useI18n()
  const [type,setType]=useState<NotifyType>(channel?.type??'bark')
  const [name,setName]=useState(channel?.name??'')
  const [fields,setFields]=useState<Record<string,string>>(channel?.fields??{})
  const [busy,setBusy]=useState<''|'save'|'test'>('')
  const [error,setError]=useState('')
  const [passed,setPassed]=useState(false)
  useEffect(()=>{const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape'&&!busy)onClose()};document.addEventListener('keydown',onKey);return()=>document.removeEventListener('keydown',onKey)},[busy,onClose])
  const kind=TYPES[type]
  const kept=(f:Field)=>!!f.secret&&!!channel?.secrets_set.includes(f.key)
  const complete=kind.fields.every(f=>!f.required||kept(f)||(fields[f.key]||'').trim())
  const edited=()=>{setError('');setPassed(false)}
  const send=async(action:'save'|'test')=>{
    if(busy)return
    edited();setBusy(action)
    try{
      if(action==='test'){
        const result=await api<NotifyTest>(`${PATH}/test`,{method:'POST',...jsonBody({id:channel?.id??'',type,fields})})
        if(result.ok)setPassed(true);else setError(t('Sending failed: {reason}',{reason:result.detail||''}))
      }else{
        onSaved(channel?await api<NotifySettings>(`${PATH}/channels/${channel.id}`,{method:'PATCH',...jsonBody({name,fields})})
          :await api<NotifySettings>(`${PATH}/channels`,{method:'POST',...jsonBody({type,name,fields})}))
        return
      }
    }catch(e){setError(t((e as Error).message))}
    setBusy('')
  }
  const heading=t(channel?'Edit notification channel':'Add notification channel')
  return <div className="modal-backdrop"><form className="modal-card notify-modal" role="dialog" aria-modal="true" aria-label={heading} onSubmit={e=>{e.preventDefault();void send('save')}}>
    <h3>{heading}</h3>
    <div className="modal-form">
      <div className="modal-field"><span>{t('Type')}</span>
        {channel?<strong>{t(kind.label)}</strong>
          :<Select width="100%" value={type} aria-label={t('Type')} disabled={!!busy} onChange={v=>{setType(v as NotifyType);setFields({});edited()}}>
            {TYPE_KEYS.map(k=><Select.Option key={k} value={k}>{t(TYPES[k].label)}</Select.Option>)}
          </Select>}
      </div>
      <label className="modal-field"><span>{t('Name')}</span>
        <input className="setting-input plain" value={name} maxLength={40} autoComplete="off" placeholder={t('Optional; tells channels of the same type apart')} onChange={e=>{setName(e.target.value);edited()}}/>
      </label>
      {kind.fields.map(f=><label key={`${type}-${f.key}`} className="modal-field"><span>{t(f.label)}{!f.required&&<em>{t('Optional')}</em>}</span>
        <input className="setting-input" type={f.secret?'password':'text'} autoComplete={f.secret?'new-password':'off'} spellCheck={false} maxLength={2048}
          placeholder={kept(f)?t('Set. Leave blank to keep it.'):f.placeholder} value={fields[f.key]||''} onChange={e=>{const value=e.target.value;setFields(v=>({...v,[f.key]:value}));edited()}}/>
        {f.hint&&<small className="modal-hint">{t(f.hint)}</small>}
      </label>)}
      {kind.note&&<p className="modal-hint">{t(kind.note)}</p>}
    </div>
    {error&&<p className="form-error" role="alert">{error}</p>}
    <div className="modal-actions notify-modal-actions">
      <Button auto scale={.8} loading={busy==='test'} disabled={!complete||busy==='save'} onClick={()=>void send('test')}>{t('Send test')}</Button>
      {passed&&<span className="notify-sent" role="status">{t('Sent. Check that it arrived.')}</span>}
      <Button auto scale={.8} disabled={!!busy} onClick={onClose}>{t('Cancel')}</Button>
      <Button auto scale={.8} type="secondary" htmlType="submit" loading={busy==='save'} disabled={!complete||busy==='test'}>{t(channel?'Save changes':'Add')}</Button>
    </div>
  </form></div>
}
