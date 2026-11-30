import { useEffect, useRef, useState } from 'react'
import { Button, Loading } from '@geist-ui/core'
import { GitBranch, Link2, Plus } from '@geist-ui/icons'
import { APIError, api, jsonBody } from '../api'
import type { GitBranches, GitImport, GitSource, GitSourceDetail, GitSources } from '../types'
import { useI18n } from '../i18n'
import { PageHeader } from '../components/PageHeader'
import { Panel } from '../components/Panel'
import { Empty } from '../components/Empty'
import { LoadError } from '../components/LoadError'
import { ConfirmModal } from '../components/ConfirmModal'
import { useResource } from '../hooks/useResource'
import { intervalLabel, isSSHRemote, sourceConnectionPayload, sourcePayload, syncIntervals } from '../lib/projects'
import { BranchSelect } from '../components/BranchSelect'

export function GitManagementPage({refresh}:{refresh:number}) {
  const {t}=useI18n()
  const list=useResource(()=>api<GitSources>('/api/v1/git-sources'),[refresh])
  const [editor,setEditor]=useState<GitSource|null|undefined>()
  const [importing,setImporting]=useState<GitSource|null>(null)
  const [pendingDelete,setPendingDelete]=useState<GitSource|null>(null)
  const [notice,setNotice]=useState('')
  const enabled=Boolean(list.data?.enabled&&list.data?.available)
  return <>
    <PageHeader title={t('Git management')} description={t('Configure HTTP, HTTPS or SSH repositories, import branches and keep projects in sync.')} actions={<>
      <Button auto scale={.8} loading={list.loading} title={t('Reload saved configurations. Use Sync now in a project to pull code.')} onClick={list.reload}>{t('Refresh list')}</Button>
      <Button auto scale={.8} type="secondary" icon={<Plus/>} disabled={!enabled} onClick={()=>{setEditor(null);setImporting(null);setNotice('')}}>{t('Add Git repository')}</Button>
    </>}/>
    {list.error&&<LoadError error={list.error} onRetry={list.reload}/>}
    {list.data&&!enabled&&<p className="git-banner" role="status">{t(!list.data.enabled?'Git sync is disabled on this server. Existing snapshots remain searchable.':'Git is unavailable on this server. Contact the administrator.')}</p>}
    {notice&&<p className="git-banner" role="status"><span>{t(notice)}</span>{notice!=='Repository settings saved.'&&notice!=='Git configuration deleted.'&&<> <a href="#repositories">{t('View My projects')}</a></>}</p>}
    {editor!==undefined&&<GitSourceEditor key={editor?.id||'new'} source={editor} onCancel={()=>setEditor(undefined)} onSaved={()=>{setEditor(undefined);setNotice('Repository settings saved.');list.reload()}}/>}
    {importing&&<GitImportForm key={importing.id} source={importing} enabled={enabled} refresh={refresh} onClose={()=>setImporting(null)} onImported={result=>{setImporting(null);setNotice(result.existing?'This branch is already imported. Manage it in My projects.':'Branch import queued. Manage sync and retrieval in My projects.');list.reload()}}/>}
    {!list.data&&!list.error&&<Loading/>}
    <div className="git-source-list">{list.data?.sources?.map(source=><Panel key={source.id} title={source.name} actions={<div className="row-actions"><Button auto scale={.7} onClick={()=>{setEditor(source);setImporting(null);setNotice('')}}>{t('Settings')}</Button><Button auto scale={.7} type="secondary" icon={<GitBranch/>} disabled={!enabled} onClick={()=>{setImporting(source);setEditor(undefined);setNotice('')}}>{t('Import branch')}</Button><Button auto scale={.7} type="error" ghost onClick={()=>{setPendingDelete(source);setNotice('')}}>{t('Delete')}</Button></div>}>
      <p className="git-remote">{source.remote_url}</p>
      <p className="settings-intro">{t(source.credential_configured?'Access credentials configured':'Public repository · no credentials')}</p>
    </Panel>)}</div>
    {list.data?.sources?.length===0&&<Empty title={t('No Git repositories yet.')} text={t('Add a Git repository, then select a branch to import.')}/>}
    {pendingDelete&&<GitSourceDeleteDialog key={pendingDelete.id} source={pendingDelete} refresh={refresh} onCancel={()=>setPendingDelete(null)} onDeleted={()=>{setPendingDelete(null);setNotice('Git configuration deleted.');list.reload()}}/>}
  </>
}

function GitSourceDeleteDialog({source,refresh,onCancel,onDeleted}:{source:GitSource;refresh:number;onCancel:()=>void;onDeleted:()=>void}) {
  const {t}=useI18n()
  const path=`/api/v1/git-sources/${encodeURIComponent(source.id)}`
  const detail=useResource(()=>api<GitSourceDetail>(path),[source.id,refresh])
  const [busy,setBusy]=useState(false),[error,setError]=useState('')
  const projects=detail.data?.repositories||[]
  const blocked=projects.length>0||error==='git_source_in_use'
  const remove=async()=>{
    if(busy||blocked||detail.loading||detail.error||!detail.data)return
    setBusy(true);setError('')
    try { await api(path,{method:'DELETE'});onDeleted() }
    catch(e) {
      if(e instanceof APIError&&e.code==='git_source_in_use') { setError(e.code);detail.reload() }
      else setError((e as Error).message)
    } finally { setBusy(false) }
  }
  const text=projects.length?t('This configuration is used by {count} managed project(s) and cannot be deleted yet.',{count:projects.length}):blocked?t('git_source_in_use'):detail.error?t('Related projects must be checked before deleting this configuration.'):detail.loading||!detail.data?t('Checking related projects…'):t('Only the Git configuration and saved credentials in BCE will be deleted. The remote repository will not be deleted.')
  return <ConfirmModal title={t('Delete Git configuration')} target={source.name} text={text}
    confirmLabel={t(blocked?'View related projects':'Delete')} danger={!blocked} busy={busy}
    confirmDisabled={!blocked&&(detail.loading||Boolean(detail.error)||!detail.data)} error={error==='git_source_in_use'?'':t(error)}
    onCancel={onCancel} onConfirm={blocked?()=>{onCancel();location.hash=`repositories?git_source=${encodeURIComponent(source.id)}`}:remove}>
    <p className="git-remote">{source.remote_url}</p>
    {detail.loading&&<Loading/>}
    {detail.error&&<LoadError error={t('Could not load related projects. Please retry.')} onRetry={detail.reload}/>}
    {projects.length>0&&<><ul className="git-delete-projects">{projects.map(p=><li key={p.repository_id}><strong>{p.name}</strong><code>{p.branch}</code></li>)}</ul><p className="modal-text">{t('Delete the related projects in My projects, then return here to remove this configuration.')}</p></>}
  </ConfirmModal>
}

function GitSourceEditor({source,onCancel,onSaved}:{source:GitSource|null;onCancel:()=>void;onSaved:()=>void}) {
  const {t}=useI18n()
  const [draft,setDraft]=useState({name:source?.name||'',remote_url:source?.remote_url||'',credential_username:source?.credential_username||'',credential_token:''})
  const ssh=isSSHRemote(draft.remote_url)
  const [clear,setClear]=useState(false),[busy,setBusy]=useState(false),[error,setError]=useState('')
  const [testing,setTesting]=useState(false),[testError,setTestError]=useState('')
  const [testResult,setTestResult]=useState<{branch_count:number;default_branch:string}|null>(null)
  const testRequest=useRef<AbortController|null>(null)
  useEffect(()=>()=>testRequest.current?.abort(),[])
  const change=(key:keyof typeof draft,value:string)=>{
    setDraft(d=>({...d,[key]:value,...(key==='remote_url'&&isSSHRemote(value)!==isSSHRemote(d.remote_url)?{credential_token:''}:{})}));setError('')
    if(key!=='name') { testRequest.current?.abort();testRequest.current=null;setTesting(false);setTestResult(null);setTestError('') }
  }
  const testConnection=async()=>{
    if(busy||testing)return
    testRequest.current?.abort()
    const controller=new AbortController()
    testRequest.current=controller
    setTesting(true);setTestResult(null);setTestError('')
    try {
      const payload=sourceConnectionPayload(draft,Boolean(source),clear)
      const result=await api<{branch_count:number;default_branch:string}>(source?`/api/v1/git-sources/${encodeURIComponent(source.id)}/test`:'/api/v1/git-sources/test',{method:'POST',...jsonBody(payload),signal:controller.signal})
      if(!controller.signal.aborted)setTestResult(result)
    } catch(e) { if(!controller.signal.aborted)setTestError((e as Error).message) }
    finally { if(!controller.signal.aborted)setTesting(false) }
  }
  const submit=async(e:React.FormEvent)=>{
    e.preventDefault();if(busy||testing)return
    setError('')
    try {
      const payload=sourcePayload(draft,Boolean(source),clear)
      setBusy(true)
      await api(source?`/api/v1/git-sources/${encodeURIComponent(source.id)}`:'/api/v1/git-sources',{method:source?'PATCH':'POST',...jsonBody(payload)})
      setDraft(d=>({...d,credential_token:''}));onSaved()
    } catch(e) { setError((e as Error).message) }
    finally { setBusy(false) }
  }
  return <Panel title={t(source?'Repository settings':'Add Git repository')}><form className="git-form git-source-form" onSubmit={submit}>
    <fieldset disabled={busy}>
      <label className="setting-field"><span>{t('Display name')}</span><input autoFocus required value={draft.name} onChange={e=>change('name',e.target.value)}/></label>
      <label className="setting-field"><span>{t('Git URL')}</span><input type="text" required readOnly={Boolean(source)} placeholder="https://git.example.com/team/repo or git@host:team/repo" value={draft.remote_url} onChange={e=>change('remote_url',e.target.value)}/><small>{t(source?'The repository URL is fixed. Create another configuration to use a different remote.':'Use an HTTP, HTTPS, ssh://host/path or user@host:path clone address. The .git suffix is optional.')}</small></label>
      {ssh?<label className="setting-field"><span>{t('SSH private key')}</span><textarea aria-label={t('SSH private key')} rows={7} autoComplete="off" spellCheck={false} disabled={clear} value={draft.credential_token} onChange={e=>change('credential_token',e.target.value)} placeholder={t(source?.credential_configured?'Configured · leave blank to keep':'Paste a private key without a passphrase')}/><small>{t('SSH uses the username in the address, or git if omitted. Only private keys without a passphrase are supported. PATs cannot be used for SSH.')}</small><small>{t('Credentials are write-only and are never shown again.')}</small></label>:<>
        <label className="setting-field"><span>{t('Authentication username')}</span><input aria-label={t('Authentication username')} autoComplete="off" placeholder={t('Optional · defaults to oauth2')} value={draft.credential_username} onChange={e=>change('credential_username',e.target.value)}/><small>{t('Optional for HTTP/HTTPS. With a PAT and no username, the server uses oauth2. Enter a username if your provider requires one.')}</small></label>
        <label className="setting-field"><span>{t('Access token (PAT) or password')}</span><input type="password" autoComplete="new-password" disabled={clear} value={draft.credential_token} onChange={e=>change('credential_token',e.target.value)} placeholder={t(source?.credential_configured?'Configured · leave blank to keep':'Optional for public repositories')}/><small>{t('Use a PAT with repository read access for HTTP/HTTPS. A password only works if your Git server allows it.')}</small><small>{t('Credentials are write-only and are never shown again.')}</small></label>
        <p className="settings-intro git-form-note">{t('Enterprise SSO: create a PAT in your Git account and authorize it for your organization if required. The enterprise sign-in password may not work for Git HTTPS.')}</p>
      </>}
      {source&&<label className="git-check"><input type="checkbox" checked={clear} onChange={e=>{setClear(e.target.checked);change('credential_token','')}}/>{t('Clear saved credentials')}</label>}
    </fieldset>
    <div className="git-connection-test">
      <Button auto type="secondary" icon={<Link2/>} disabled={busy||testing||!draft.remote_url.trim()} loading={testing} aria-busy={testing} onClick={testConnection}>{t(testing?'Testing connection…':'Test connection')}</Button>
      <small>{t(draft.remote_url.trim()?'Checks remote access without saving. Reads branches only; no code is imported.':'Enter a Git URL to test the connection.')}</small>
    </div>
    {testResult&&<p className="git-banner git-connection-success" role="status">{t('Connection successful · {count} branches found.',{count:testResult.branch_count})}{testResult.default_branch&&<> {t('Default branch: {branch}',{branch:testResult.default_branch})}</>}{testResult.branch_count===0&&<> {t('No remote branches found. Push a branch before importing.')}</>}</p>}
    {testError&&<p className="form-error" role="alert">{t('Connection test failed: {error}',{error:t(testError)})}</p>}
    {error&&<p className="form-error" role="alert">{t(error)}</p>}
    <div className="settings-actions"><Button auto disabled={busy} onClick={onCancel}>{t('Cancel')}</Button><Button auto type="secondary" htmlType="submit" loading={busy} disabled={testing}>{t('Save repository')}</Button></div>
  </form></Panel>
}

function GitImportForm({source,enabled,refresh,onClose,onImported}:{source:GitSource;enabled:boolean;refresh:number;onClose:()=>void;onImported:(result:GitImport)=>void}) {
  const {t}=useI18n()
  const path=`/api/v1/git-sources/${encodeURIComponent(source.id)}`
  const detail=useResource(()=>api<GitSourceDetail>(path),[source.id,refresh])
  const branches=useResource(()=>enabled?api<GitBranches>(path+'/branches'):Promise.resolve({branches:[],default_branch:''}),[source.id,enabled])
  const [branch,setBranch]=useState(''),[name,setName]=useState(source.name),[interval,setInterval]=useState(900)
  const [busy,setBusy]=useState(false),[error,setError]=useState('')
  useEffect(()=>{if(branches.data)setBranch(cur=>branches.data!.branches.includes(cur)?cur:branches.data!.default_branch||branches.data!.branches[0]||'')},[branches.data])
  const existing=detail.data?.repositories?.find(p=>p.branch===branch)
  const submit=async(e:React.FormEvent)=>{
    e.preventDefault();if(busy||!branch||!enabled)return
    if(existing||detail.loading||detail.error||branches.loading||branches.error)return
    setBusy(true);setError('')
    try { onImported(await api<GitImport>(path+'/repositories',{method:'POST',...jsonBody({branch,name:name.trim(),interval_seconds:interval})})) }
    catch(e) { setError((e as Error).message) }
    finally { setBusy(false) }
  }
  return <div className="git-import-panel"><Panel title={t('Import branch')} actions={<Button auto scale={.7} disabled={busy} onClick={onClose}>{t('Close')}</Button>}>
    <p className="git-remote">{source.remote_url}</p>
    {detail.error&&<LoadError error={detail.error} onRetry={detail.reload}/>}
    {enabled&&<>
      <p className="settings-intro">{t('Select a remote branch to create a project. Manage sync and retrieval in My projects.')}</p>
      {branches.error&&<LoadError error={branches.error} onRetry={branches.reload}/>}
      {branches.loading&&!branches.data&&<Loading/>}
      {branches.data?.branches.length===0&&!branches.loading&&<p className="git-banner">{t('No remote branches found. Push a branch before importing.')}</p>}
      <form className="git-form" onSubmit={submit}><fieldset disabled={busy}>
        <div className="setting-field"><span><label htmlFor="git-import-branch">{t('Branch')}</label></span><BranchSelect branches={branches.data?.branches||[]} defaultBranch={branches.data?.default_branch} imported={detail.data?.repositories?.map(p=>p.branch||'')||[]} value={branch} onChange={setBranch} disabled={busy||branches.loading||Boolean(branches.error)||detail.loading||Boolean(detail.error)}/></div>
        {!existing&&<>
          <label className="setting-field"><span>{t('Display name')}</span><input required value={name} onChange={e=>setName(e.target.value)}/></label>
          <label className="setting-field"><span>{t('Sync interval')}</span><select aria-label={t('Sync interval')} value={interval} onChange={e=>setInterval(Number(e.target.value))}>{syncIntervals.map(n=><option key={n} value={n}>{t(intervalLabel(n))}</option>)}</select></label>
        </>}
      </fieldset>
      {existing&&<p className="git-banner"><span>{t('This branch is already imported. Manage it in My projects.')}</span> <a href="#repositories">{t('View My projects')}</a></p>}
      {error&&<p className="form-error" role="alert">{t(error)}</p>}
      <div className="settings-actions"><Button auto scale={.8} disabled={busy||branches.loading} onClick={()=>{branches.reload();detail.reload()}}>{t('Refresh branches')}</Button>{!existing&&<Button auto type="secondary" htmlType="submit" loading={busy} disabled={!branch||!name.trim()||Boolean(branches.error)||branches.loading||detail.loading||Boolean(detail.error)}>{t('Create & sync')}</Button>}</div></form>
    </>}
  </Panel></div>
}
