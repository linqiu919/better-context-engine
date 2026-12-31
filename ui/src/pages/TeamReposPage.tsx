import { useState } from 'react'
import { Button, Input, Loading, Select } from '@geist-ui/core'
import { Link, Plus, Trash2 } from '../icons'
import { api, jsonBody } from '../api'
import { isManager } from '../nav'
import type { Team, TeamRepo } from '../types'
import { useI18n } from '../i18n'
import { ConfirmModal } from '../components/ConfirmModal'
import { Empty } from '../components/Empty'
import { Choice, FormModal } from '../components/FormModal'
import { LoadError } from '../components/LoadError'
import { PageHeader } from '../components/PageHeader'
import { RowActions } from '../components/RowMenu'
import { teamApi } from '../components/TeamModals'
import { useResource } from '../hooks/useResource'
import { formatDate } from '../lib/format'

// TeamReposPage lists the repositories a team works on. Their addresses tell
// which workspaces of its members belong together.
export function TeamReposPage({team}:{team:Team}){
  const {t,language}=useI18n()
  const manage=isManager(team),comma=language==='zh'?'、':', '
  const list=useResource(()=>api<{repos:TeamRepo[];workspaces:string[]}>(teamApi(team.id,'/repos')),[team.id])
  // A new repository, or another address for one.
  const [adding,setAdding]=useState<{repo?:TeamRepo}|null>(null)
  const [removing,setRemoving]=useState<TeamRepo|null>(null)
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  const remove=async()=>{
    if(!removing||busy)return
    setBusy(true);setError('')
    try{await api(teamApi(team.id,`/repos/${encodeURIComponent(removing.id)}`),{method:'DELETE'});setRemoving(null);list.reload()}
    catch(e){setError(t((e as Error).message))}
    finally{setBusy(false)}
  }
  if(!list.data)return list.error?<LoadError error={list.error} onRetry={list.reload}/>:<Loading/>
  const {repos,workspaces}=list.data
  return <>
    <PageHeader title={t('Repositories')} actions={manage&&<Button auto scale={.7} type="secondary" icon={<Plus/>} onClick={()=>setAdding({})}>{t('Add repository')}</Button>}/>
    <p className="settings-intro">{t('BCE recognizes the same repository on every member’s computer by its remote address, whatever the folder is called.')}</p>
    {list.error&&<LoadError error={list.error} onRetry={list.reload}/>}
    {!repos.length?<Empty title={t('No repositories yet.')} text={t(manage?'Add one from your own workspaces or by its address.':'The team’s administrators can add them.')}/>
    :<div className="data-table-wrap" role="region" tabIndex={0} aria-label={t('Repositories')}>
      <table className="data-table fixed-table card-table repo-table">
        <thead><tr><th>{t('Name')}</th><th>{t('Recognized by')}</th><th>{t('Added')}</th><th/></tr></thead>
        <tbody>{repos.map(r=>{const labels=[...new Set(r.keys.map(k=>k.label))].join(comma);return <tr key={r.id}>
          <td className="c-main"><strong className="cut" title={r.name}>{r.name}</strong></td>
          <td className="c-meta" title={labels}>{labels}</td>
          <td className="c-side">{formatDate(r.created_at,language)}</td>
          <td className="c-act">{manage&&<RowActions items={[
            {label:t('Add address'),icon:<Link/>,onAction:()=>setAdding({repo:r})},
            {label:t('Remove'),icon:<Trash2/>,danger:true,onAction:()=>{setError('');setRemoving(r)}},
          ]}/>}</td>
        </tr>})}</tbody>
      </table>
    </div>}
    {adding&&<RepoModal team={team} repo={adding.repo} workspaces={workspaces} onClose={()=>setAdding(null)} onSaved={()=>{setAdding(null);list.reload()}}/>}
    {removing&&<ConfirmModal title={t('Remove repository')} target={removing.name} text={t('Members’ workspaces are no longer recognized as this repository. No code or index is deleted.')}
      confirmLabel={t('Remove')} danger busy={busy} error={error} onCancel={()=>setRemoving(null)} onConfirm={()=>void remove()}/>}
  </>
}

function RepoModal({team,repo,workspaces,onClose,onSaved}:{team:Team;repo?:TeamRepo;workspaces:string[];onClose:()=>void;onSaved:()=>void}){
  const {t}=useI18n()
  const [from,setFrom]=useState<'workspace'|'address'>(workspaces.length?'workspace':'address')
  const [workspace,setWorkspace]=useState(workspaces[0]||'')
  const [address,setAddress]=useState('')
  const [name,setName]=useState('')
  const source=from==='workspace'?{workspace}:{address:address.trim()}
  return <FormModal title={t(repo?'Add address':'Add repository')} target={repo?.name} text={repo?t('For a mirror or a second address of the same repository.'):undefined} submitLabel={t('Add')} disabled={!Object.values(source)[0]} onClose={onClose}
    onSubmit={async()=>{await api(teamApi(team.id,repo?`/repos/${encodeURIComponent(repo.id)}/keys`:'/repos'),{method:'POST',...jsonBody(repo?source:{...source,name:name.trim()})});onSaved()}}>
    {workspaces.length>0&&<Choice label={t('Source')} value={from} onChange={setFrom} options={[['workspace',t('My workspaces')],['address',t('Clone address')]]}/>}
    {from==='workspace'?<div className="modal-field"><span>{t('Workspace')}</span>
      <Select width="100%" value={workspace} onChange={v=>setWorkspace(String(v))} aria-label={t('Workspace')}>{workspaces.map(w=><Select.Option key={w} value={w}>{w}</Select.Option>)}</Select></div>
    :<div><Input crossOrigin="" width="100%" autoFocus autoComplete="off" placeholder="git@github.com:org/repo.git" value={address} onChange={e=>setAddress(e.target.value)}>{t('Clone address')}</Input>
      <p className="modal-hint">{t('Only a fingerprint and the repository name are stored; HTTPS and SSH addresses count as the same.')}</p></div>}
    {!repo&&<Input crossOrigin="" width="100%" autoComplete="off" maxLength={128} placeholder={t('Optional')} value={name} onChange={e=>setName(e.target.value)}>{t('Name')}</Input>}
  </FormModal>
}
