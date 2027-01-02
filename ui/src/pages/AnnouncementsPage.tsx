import { useEffect, useState } from 'react'
import { Loading } from '@geist-ui/core'
import { Button } from '../components/Button'
import { Bell, Edit2, Eye, Trash2 } from '../icons'
import { api, jsonBody } from '../api'
import type { Announcement } from '../types'
import { toast } from '../components/Toasts'
import { useI18n } from '../i18n'
import { FieldError } from '../components/Field'
import { useCheck, type Check } from '../hooks/useCheck'
import { need } from '../lib/checks'
import { Markdown } from '../Markdown'
import { PageHeader } from '../components/PageHeader'
import { Panel } from '../components/Panel'
import { RowActions } from '../components/RowMenu'
import { Setting } from '../components/Setting'
import { Segmented } from '../components/Segmented'
import { Toggle } from '../components/SettingRow'
import { Empty } from '../components/Empty'
import { Pagination } from '../components/Pagination'
import { ConfirmModal } from '../components/ConfirmModal'
import { usePaged } from '../hooks/usePaged'
import { useLeaving } from '../hooks/useLeaving'
import { formatRecent } from '../lib/format'
import { useResource, waiting } from '../hooks/useResource'
import { LoadError } from '../components/LoadError'
import { useEscape } from '../hooks/useEscape'

type Draft={title:string;content:string}
const EMPTY:Draft={title:'',content:''}
const useDraftCheck=(draft:Draft)=>{const {t}=useI18n();return useCheck({title:need(t,t('Title'),draft.title),content:need(t,t('Content'),draft.content)})}

// AnnouncementsPage publishes Markdown announcements and manages the history;
// users see the newest one as a popup when they open the console.
export function AnnouncementsPage(){
  const {t,language}=useI18n()
  const list=useResource(()=>api<{announcements:Announcement[]}>('/api/v1/admin/announcements').then(v=>v.announcements||[]),[])
  const items=list.data,setItems=list.setData
  const [draft,setDraft]=useState<Draft>(EMPTY)
  const [busy,setBusy]=useState(false)
  const [round,setRound]=useState(0)
  const [viewing,setViewing]=useState<Announcement|null>(null)
  const [editing,setEditing]=useState<Announcement|null>(null)
  const [pendingDelete,setPendingDelete]=useState<Announcement|null>(null)
  const [deleting,setDeleting]=useState(false)
  const pager=usePaged(items||[])
  const rows=useLeaving<HTMLTableSectionElement>()
  const load=list.reload
  useEscape(()=>setViewing(null),false,!!viewing)
  const check=useDraftCheck(draft)
  const publish=async()=>{
    if(busy||!check.ok())return
    setBusy(true)
    try{
      await api('/api/v1/admin/announcements',{method:'POST',...jsonBody({title:draft.title.trim(),content:draft.content})})
      setDraft(EMPTY);setRound(n=>n+1);load();toast.ok('Announcement published')
    }catch(e){toast.error(e)}
    finally{setBusy(false)}
  }
  const confirmDelete=async()=>{
    if(!pendingDelete||deleting)return
    setDeleting(true)
    try{
      const gone=pendingDelete.id
      await api(`/api/v1/admin/announcements/${gone}`,{method:'DELETE'})
      setPendingDelete(null);toast.ok('Deleted')
      rows.leave(String(gone),()=>{setItems(v=>v&&v.filter(a=>a.id!==gone));load()})
    }catch(e){toast.error(e)}
    finally{setDeleting(false)}
  }
  if(waiting(list))return <Loading/>
  const latest=items?.[0]?.id
  return <>
    <PageHeader title={t('Announcements')}/>
    <Panel title={t('Publish announcement')}>
      {/* A new round starts on the Write tab again. */}
      <AnnouncementEditor key={round} check={check} value={draft} rows={8} onChange={next=>{setDraft(next)}}/>
      <div className="settings-actions"><Button auto scale={.8} type="secondary" loading={busy} onClick={publish}>{t('Publish')}</Button></div>
    </Panel>
    <Panel title={t('Published announcements')} flush>
      {list.error&&<div className="panel-note"><LoadError error={list.error} onRetry={list.reload}/></div>}
      {items&&(items.length===0?<Empty icon={Bell} title={t('No announcements yet.')} text={t('Published announcements will be listed here.')}/>:<>
        <div className="data-table-wrap" role="region" tabIndex={0} aria-label={t('Published announcements')}>
          <table className="data-table fixed-table announcement-table">
            <thead><tr><th>{t('Title')}</th><th>{t('Publisher')}</th><th>{t('Published at')}</th><th className="num">{t('Action')}</th></tr></thead>
            <tbody ref={rows.ref}>{pager.paged.map(a=><tr key={a.id} data-key={a.id} className={rows.leaving===String(a.id)?'row-leaving':undefined}>
              <td><div className="cell-line"><strong title={a.title}>{a.title}</strong>{a.id===latest&&<span className="scope-pill ingest">{t('Latest')}</span>}</div></td>
              <td title={a.author}>{a.author}</td>
              <td>{formatRecent(a.created_at,language)}{a.updated_at&&<small title={t('Edited {time}',{time:formatRecent(a.updated_at,language)})}>{t('Edited')}</small>}</td>
              <td className="num"><RowActions items={[
                {label:t('View'),icon:<Eye/>,onAction:()=>setViewing(a)},
                {label:t('Edit'),icon:<Edit2/>,onAction:()=>setEditing(a)},
                {label:t('Delete'),icon:<Trash2/>,danger:true,disabled:rows.leaving===String(a.id),onAction:()=>{setPendingDelete(a)}},
              ]}/></td>
            </tr>)}</tbody>
          </table>
        </div>
        <Pagination total={pager.total} page={pager.page} onChange={pager.setPage}/>
      </>)}
    </Panel>
    {viewing&&<div className="modal-backdrop" onClick={()=>setViewing(null)}><div className="modal-card announcement-card" role="dialog" aria-modal="true" aria-label={t('Announcement')} onClick={e=>e.stopPropagation()}>
      <span className="announcement-kicker"><Bell size={13}/>{t('Announcement')}</span>
      <h3>{viewing.title}</h3>
      <div className="announcement-body"><Markdown source={viewing.content}/></div>
      <div className="modal-actions announcement-actions"><small>{viewing.author} · {formatRecent(viewing.created_at,language)}</small><Button auto scale={.8} onClick={()=>setViewing(null)}>{t('Close')}</Button></div>
    </div></div>}
    {editing&&<EditModal announcement={editing} latest={editing.id===latest} onClose={()=>setEditing(null)} onSaved={(next,renotified)=>{
      setEditing(null);setItems(v=>v&&v.map(a=>a.id===next.id?next:a))
      toast.ok(renotified?'Saved. The announcement will be shown to all users again.':'Saved')
    }}/>}
    {pendingDelete&&<ConfirmModal
      title={t('Delete announcement')} target={pendingDelete.title}
      text={t('Delete this announcement? Users who have not seen it yet will no longer get the popup.')}
      confirmLabel={t('Delete')} danger busy={deleting}
      onCancel={()=>{setPendingDelete(null)}} onConfirm={confirmDelete}/>}
  </>
}

function AnnouncementEditor({value,check,rows,onChange}:{value:Draft;check:Check;rows:number;onChange:(value:Draft)=>void}){
  const {t}=useI18n()
  const [tab,setTab]=useState<'write'|'preview'>('write')
  const missing=check.of('content')
  useEffect(()=>{if(missing)setTab('write')},[missing])
  return <div className="announce-form">
    <Setting label={t('Title')} error={check.of('title')}><input aria-invalid={!!check.of('title')||undefined} value={value.title} onChange={e=>onChange({...value,title:e.target.value})} maxLength={200}/></Setting>
    <div className="announce-editor">
      <div className="announce-editor-head"><span>{t('Content')}</span><Segmented value={tab} onChange={setTab} label={t('Content')} options={[['write',t('Write')],['preview',t('Preview')]] as const}/></div>
      {tab==='write'
        ?<textarea value={value.content} aria-label={t('Content')} aria-invalid={!!missing||undefined} onChange={e=>onChange({...value,content:e.target.value})} rows={rows} placeholder={t('Markdown supported: # headings, **bold**, `code`, lists, links, quotes.')}/>
        :<div className="announce-preview" style={{minHeight:`${rows*1.35}rem`}}>{value.content.trim()?<Markdown source={value.content}/>:<p className="settings-intro">{t('Nothing to preview yet.')}</p>}</div>}
      <FieldError text={missing}/>
    </div>
  </div>
}

// EditModal changes a published announcement. Only the newest one pops up, so
// only it can be shown to everyone again. Escape and the backdrop never throw
// away unsaved text; Cancel does.
function EditModal({announcement,latest,onClose,onSaved}:{announcement:Announcement;latest:boolean;onClose:()=>void;onSaved:(next:Announcement,renotified:boolean)=>void}){
  const {t,language}=useI18n()
  const [draft,setDraft]=useState<Draft>({title:announcement.title,content:announcement.content})
  const [renotify,setRenotify]=useState(false)
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  const [warned,setWarned]=useState(false)
  const changed=draft.title.trim()!==announcement.title||draft.content!==announcement.content
  const dismiss=()=>{if(busy)return;if(changed)setWarned(true);else onClose()}
  useEscape(dismiss)
  const check=useDraftCheck(draft)
  const save=async()=>{
    if(busy||!check.ok())return
    setBusy(true);setError('')
    try{onSaved(await api<Announcement>(`/api/v1/admin/announcements/${announcement.id}`,{method:'PATCH',...jsonBody({title:draft.title.trim(),content:draft.content,renotify})}),renotify)}
    catch(e){setError(t((e as Error).message));setBusy(false)}
  }
  return <div className="modal-backdrop" onClick={dismiss}><div className="modal-card announcement-edit" role="dialog" aria-modal="true" aria-label={t('Edit announcement')} onClick={e=>e.stopPropagation()}>
    <h3>{t('Edit announcement')}</h3>
    <AnnouncementEditor check={check} value={draft} rows={11} onChange={next=>{setDraft(next);setWarned(false);setError('')}}/>
    {latest?<div className="renotify"><div><strong>{t('Show to all users again')}</strong><small>{t('For substantive changes. Not needed when only correcting the text.')}</small></div><Toggle label={t('Show to all users again')} checked={renotify} onChange={setRenotify}/></div>
      :<p className="renotify"><small>{t('This is not the latest announcement; changes to it do not trigger a popup.')}</small></p>}
    {error&&<p className="form-error">{error}</p>}
    <div className="modal-actions announcement-actions">
      {warned&&changed?<small className="warn" role="alert">{t('There are unsaved changes. Select Cancel to discard them.')}</small>
        :<small>{announcement.author} · {formatRecent(announcement.created_at,language)}{announcement.updated_at&&` · ${t('Edited {time}',{time:formatRecent(announcement.updated_at,language)})}`}</small>}
      <Button auto scale={.8} disabled={busy} onClick={onClose}>{t('Cancel')}</Button>
      <Button auto scale={.8} type="secondary" loading={busy} disabled={!(changed||renotify)} onClick={()=>void save()}>{t('Save changes')}</Button>
    </div>
  </div></div>
}
