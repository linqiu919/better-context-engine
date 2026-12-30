import { useEffect, useState } from 'react'
import { Button, Loading } from '@geist-ui/core'
import { Bell, List } from '@geist-ui/icons'
import { api, jsonBody } from '../api'
import type { Announcement } from '../types'
import { useI18n } from '../i18n'
import { Markdown } from '../Markdown'
import { PageHeader } from '../components/PageHeader'
import { Panel } from '../components/Panel'
import { Setting } from '../components/Setting'
import { Segmented } from '../components/Segmented'
import { Toggle } from '../components/SettingRow'
import { Empty } from '../components/Empty'
import { Pagination } from '../components/Pagination'
import { ConfirmModal } from '../components/ConfirmModal'
import { usePaged } from '../hooks/usePaged'
import { useLeaving } from '../hooks/useLeaving'
import { formatRecent } from '../lib/format'
import { useResource } from '../hooks/useResource'
import { LoadError } from '../components/LoadError'

type Draft={title:string;content:string}
const EMPTY:Draft={title:'',content:''}

// AnnouncementsPage publishes Markdown announcements and manages the history;
// users see the newest one as a popup when they open the console.
export function AnnouncementsPage(){
  const {t,language}=useI18n()
  const list=useResource(()=>api<{announcements:Announcement[]}>('/api/v1/admin/announcements').then(v=>v.announcements||[]),[])
  const items=list.data,setItems=list.setData
  const [draft,setDraft]=useState<Draft>(EMPTY)
  const [busy,setBusy]=useState(false)
  const [published,setPublished]=useState(false)
  const [round,setRound]=useState(0)
  const [error,setError]=useState('')
  const [viewing,setViewing]=useState<Announcement|null>(null)
  const [editing,setEditing]=useState<Announcement|null>(null)
  const [notice,setNotice]=useState('')
  const [pendingDelete,setPendingDelete]=useState<Announcement|null>(null)
  const [deleting,setDeleting]=useState(false)
  const [deleteError,setDeleteError]=useState('')
  const pager=usePaged(items||[])
  const rows=useLeaving<HTMLTableSectionElement>()
  const load=list.reload
  useEffect(()=>{if(!viewing)return;const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape')setViewing(null)};document.addEventListener('keydown',onKey);return()=>document.removeEventListener('keydown',onKey)},[viewing])
  useEffect(()=>{if(!notice)return;const timer=window.setTimeout(()=>setNotice(''),4000);return()=>window.clearTimeout(timer)},[notice])
  const publish=async()=>{
    if(busy)return
    setBusy(true);setPublished(false);setError('')
    try{
      await api('/api/v1/admin/announcements',{method:'POST',...jsonBody({title:draft.title.trim(),content:draft.content})})
      setDraft(EMPTY);setRound(n=>n+1);setPublished(true);load()
    }catch(e){setError(t((e as Error).message))}
    finally{setBusy(false)}
  }
  const confirmDelete=async()=>{
    if(!pendingDelete||deleting)return
    setDeleting(true);setDeleteError('')
    try{
      const gone=pendingDelete.id
      await api(`/api/v1/admin/announcements/${gone}`,{method:'DELETE'})
      setPendingDelete(null)
      rows.leave(String(gone),()=>{setItems(v=>v&&v.filter(a=>a.id!==gone));load()})
    }catch(e){setDeleteError(t((e as Error).message))}
    finally{setDeleting(false)}
  }
  const latest=items?.[0]?.id
  return <>
    <PageHeader title={t('Announcements')}/>
    <Panel title={t('Publish announcement')} icon={Bell}>
      {/* A new round starts on the Write tab again; editing the draft makes the
          last publish outcome stale. */}
      <AnnouncementEditor key={round} value={draft} rows={8} onChange={next=>{setDraft(next);setPublished(false);setError('')}}/>
      {error&&<p className="form-error">{error}</p>}
      <div className="settings-actions">{published&&<span role="status">{t('Announcement published')}</span>}<Button auto type="secondary" loading={busy} disabled={!draft.title.trim()||!draft.content.trim()} onClick={publish}>{t('Publish')}</Button></div>
    </Panel>
    <Panel title={t('Published announcements')} icon={List} flush actions={notice&&<span className="test-passed" role="status">{notice}</span>}>
      {list.error&&<div className="panel-note"><LoadError error={list.error} onRetry={list.reload}/></div>}
      {!items?!list.error&&<div className="panel-note"><Loading/></div>:items.length===0?<Empty title={t('No announcements yet.')} text={t('Published announcements will be listed here.')}/>:<>
        <div className="data-table-wrap" role="region" tabIndex={0} aria-label={t('Published announcements')}>
          <table className="data-table fixed-table announcement-table">
            <thead><tr><th>{t('Title')}</th><th>{t('Publisher')}</th><th>{t('Published at')}</th><th className="num">{t('Action')}</th></tr></thead>
            <tbody ref={rows.ref}>{pager.paged.map(a=><tr key={a.id} data-key={a.id} className={rows.leaving===String(a.id)?'row-leaving':undefined}>
              <td><div className="cell-line"><strong title={a.title}>{a.title}</strong>{a.id===latest&&<span className="scope-pill ingest">{t('Latest')}</span>}</div></td>
              <td title={a.author}>{a.author}</td>
              <td>{formatRecent(a.created_at,language)}{a.updated_at&&<small title={t('Edited {time}',{time:formatRecent(a.updated_at,language)})}>{t('Edited')}</small>}</td>
              <td className="num"><div className="text-actions">
                <button type="button" className="text-link" onClick={()=>setViewing(a)}>{t('View')}</button>
                <button type="button" className="text-link" onClick={()=>setEditing(a)}>{t('Edit')}</button>
                <button type="button" className="text-link danger" disabled={rows.leaving===String(a.id)} onClick={()=>{setPendingDelete(a);setDeleteError('')}}>{t('Delete')}</button>
              </div></td>
            </tr>)}</tbody>
          </table>
        </div>
        <Pagination total={pager.total} page={pager.page} onChange={pager.setPage}/>
      </>}
    </Panel>
    {viewing&&<div className="modal-backdrop" onClick={()=>setViewing(null)}><div className="modal-card announcement-card" role="dialog" aria-modal="true" aria-label={t('Announcement')} onClick={e=>e.stopPropagation()}>
      <span className="announcement-kicker"><Bell size={13}/>{t('Announcement')}</span>
      <h3>{viewing.title}</h3>
      <div className="announcement-body"><Markdown source={viewing.content}/></div>
      <div className="modal-actions announcement-actions"><small>{viewing.author} · {formatRecent(viewing.created_at,language)}</small><Button auto scale={.8} onClick={()=>setViewing(null)}>{t('Close')}</Button></div>
    </div></div>}
    {editing&&<EditModal announcement={editing} latest={editing.id===latest} onClose={()=>setEditing(null)} onSaved={(next,renotified)=>{
      setEditing(null);setItems(v=>v&&v.map(a=>a.id===next.id?next:a))
      setNotice(t(renotified?'Saved. The announcement will be shown to all users again.':'Saved'))
    }}/>}
    {pendingDelete&&<ConfirmModal
      title={t('Delete announcement')} target={pendingDelete.title}
      text={t('Delete this announcement? Users who have not seen it yet will no longer get the popup.')}
      confirmLabel={t('Delete')} danger busy={deleting} error={deleteError}
      onCancel={()=>{setPendingDelete(null);setDeleteError('')}} onConfirm={confirmDelete}/>}
  </>
}

function AnnouncementEditor({value,rows,onChange}:{value:Draft;rows:number;onChange:(value:Draft)=>void}){
  const {t}=useI18n()
  const [tab,setTab]=useState<'write'|'preview'>('write')
  return <div className="announce-form">
    <Setting label={t('Title')}><input value={value.title} onChange={e=>onChange({...value,title:e.target.value})} maxLength={200}/></Setting>
    <div className="announce-editor">
      <div className="announce-editor-head"><span>{t('Content')}</span><Segmented value={tab} onChange={setTab} label={t('Content')} options={[['write',t('Write')],['preview',t('Preview')]] as const}/></div>
      {tab==='write'
        ?<textarea value={value.content} aria-label={t('Content')} onChange={e=>onChange({...value,content:e.target.value})} rows={rows} placeholder={t('Markdown supported: # headings, **bold**, `code`, lists, links, quotes.')}/>
        :<div className="announce-preview" style={{minHeight:`${rows*1.35}rem`}}>{value.content.trim()?<Markdown source={value.content}/>:<p className="settings-intro">{t('Nothing to preview yet.')}</p>}</div>}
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
  useEffect(()=>{const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape')dismiss()};document.addEventListener('keydown',onKey);return()=>document.removeEventListener('keydown',onKey)})
  const save=async()=>{
    if(busy)return
    setBusy(true);setError('')
    try{onSaved(await api<Announcement>(`/api/v1/admin/announcements/${announcement.id}`,{method:'PATCH',...jsonBody({title:draft.title.trim(),content:draft.content,renotify})}),renotify)}
    catch(e){setError(t((e as Error).message));setBusy(false)}
  }
  return <div className="modal-backdrop" onClick={dismiss}><div className="modal-card announcement-edit" role="dialog" aria-modal="true" aria-label={t('Edit announcement')} onClick={e=>e.stopPropagation()}>
    <h3>{t('Edit announcement')}</h3>
    <AnnouncementEditor value={draft} rows={11} onChange={next=>{setDraft(next);setWarned(false);setError('')}}/>
    {latest?<div className="renotify"><div><strong>{t('Show to all users again')}</strong><small>{t('For substantive changes. Not needed when only correcting the text.')}</small></div><Toggle label={t('Show to all users again')} checked={renotify} onChange={setRenotify}/></div>
      :<p className="renotify"><small>{t('This is not the latest announcement; changes to it do not trigger a popup.')}</small></p>}
    {error&&<p className="form-error">{error}</p>}
    <div className="modal-actions announcement-actions">
      {warned&&changed?<small className="warn" role="alert">{t('There are unsaved changes. Select Cancel to discard them.')}</small>
        :<small>{announcement.author} · {formatRecent(announcement.created_at,language)}{announcement.updated_at&&` · ${t('Edited {time}',{time:formatRecent(announcement.updated_at,language)})}`}</small>}
      <Button auto scale={.8} disabled={busy} onClick={onClose}>{t('Cancel')}</Button>
      <Button auto scale={.8} type="secondary" loading={busy} disabled={!draft.title.trim()||!draft.content.trim()||!(changed||renotify)} onClick={()=>void save()}>{t('Save changes')}</Button>
    </div>
  </div></div>
}
