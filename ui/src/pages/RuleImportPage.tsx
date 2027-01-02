import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Loading } from '@geist-ui/core'
import { Select } from '../components/Select'
import { Button } from '../components/Button'
import { Check, ChevronRight, Info, UploadCloud } from '../icons'
import { api, jsonBody } from '../api'
import type { RuleDocument, RuleDraft, RuleList, RuleSettings, RuleStatus, Team } from '../types'
import { toast } from '../components/Toasts'
import { useI18n } from '../i18n'
import { FieldError } from '../components/Field'
import { useCheck } from '../hooks/useCheck'
import { need } from '../lib/checks'
import { projectPath } from '../nav'
import { FormModal } from '../components/FormModal'
import { LoadError } from '../components/LoadError'
import { PageHeader } from '../components/PageHeader'
import { RuleFields, TargetSelect } from '../components/RuleFields'
import { Segmented } from '../components/Segmented'
import { useResource, waiting, type Resource } from '../hooks/useResource'
import { TRIGGERS, cleanRule, complete, defaultTarget, ruleProblems, targetBody, type Target } from '../lib/rules'

const MAX_BYTES=5*1024*1024
type Source={project:string;path:string}
type Loaded=RuleDocument&{source?:Source}
type Way='project'|'file'|'text'

const readBase64=(file:File)=>new Promise<string>((done,fail)=>{
  const reader=new FileReader()
  reader.onload=()=>done(String(reader.result).replace(/^[^,]*,/,''))
  reader.onerror=()=>fail(new Error('this file cannot be read'))
  reader.readAsDataURL(file)
})

// RuleImportPage splits a document into rules and has a person check them
// beside the original before they apply. With file, that file of the project is
// read right away.
export function RuleImportPage({rules,team,project,file,onNavigate,onDirty}:{rules:Resource<RuleList>;team?:Team;project:string;file:string;onNavigate:(path:string)=>void;onDirty:(dirty:boolean)=>void}){
  const {t}=useI18n()
  const [doc,setDoc]=useState<Loaded|null>(null)
  const [busy,setBusy]=useState('')
  const [error,setError]=useState('')
  // What was chosen and pasted outlives a document that could not be read.
  const [way,setWay]=useState<Way|''>(''),[text,setText]=useState('')
  const turn=useRef(0)
  const list=rules.data
  const parse=async(name:string,body:()=>Promise<object>|object,source?:Source)=>{
    const id=++turn.current
    setBusy(name);setError('')
    try{
      const parsed=await api<RuleDocument>('/api/v1/rules/import/parse',{method:'POST',...jsonBody(await body())})
      if(id===turn.current)setDoc({...parsed,source})
    }catch(e){if(id===turn.current)setError((e as Error).message)}
    finally{if(id===turn.current)setBusy('')}
  }
  const readFile=(p:string,path:string)=>parse(path,()=>({project:p,path}),{project:p,path})
  useEffect(()=>{if(project&&file)void readFile(project,file);return()=>{turn.current++}},[project,file])
  const dirty=!!doc
  useEffect(()=>{onDirty(dirty);return()=>onDirty(false)},[dirty,onDirty])
  if(!list)return <><PageHeader title={t('Import rules')}/>{rules.error?<LoadError error={rules.error} onRetry={rules.reload}/>:<Loading/>}</>
  if(doc)return <Review key={doc.name} doc={doc} list={list} start={defaultTarget(list,list.projects.find(p=>p.id===(doc.source?.project||project)),team?.id)}
    onBack={()=>setDoc(null)} onDone={()=>{onDirty(false);rules.reload()}} onNavigate={onNavigate}/>
  return <><PageHeader title={t('Import rules')} description={t('Rules are split from your document. Nothing applies until you have checked it.')}/>
    {busy?<div className="rule-reading" role="status"><Loading/><strong>{busy}</strong><p>{t('Splitting it into rules. A long document can take a minute.')}</p><button type="button" className="text-link" onClick={()=>{turn.current++;setBusy('')}}>{t('Cancel')}</button></div>
    :<SourcePicker list={list} project={project} error={error} chosen={way} onWay={setWay} text={text} setText={setText} onProjectFile={readFile} onUpload={(f:File)=>parse(f.name,async()=>({project,name:f.name,data:await readBase64(f)}))} onText={(text:string)=>parse(t('Pasted text'),()=>({project,name:t('Pasted text'),text}))}/>}
  </>
}

function SourcePicker({list,project,error,chosen,onWay,text,setText,onProjectFile,onUpload,onText}:{list:RuleList;project:string;error:string;chosen:Way|'';onWay:(way:Way)=>void;text:string;setText:(text:string)=>void;onProjectFile:(project:string,path:string)=>void;onUpload:(file:File)=>void;onText:(text:string)=>void}){
  const {t}=useI18n()
  const readable=list.projects.filter(p=>p.files)
  const way=chosen||(readable.some(p=>p.id===project)?'project':'file')
  const [from,setFrom]=useState(readable.find(p=>p.id===project)?.id||readable[0]?.id||'')
  const [over,setOver]=useState(false)
  const [refused,setRefused]=useState('')
  const picker=useRef<HTMLInputElement>(null)
  const check=useCheck({text:way==='text'&&need(t,t('Text'),text)})
  const files=useResource(()=>from?api<{files:string[]}>(`/api/v1/rules/files?project=${encodeURIComponent(from)}`).then(v=>v.files):Promise.resolve([]),[from])
  const upload=(file?:File)=>{
    if(!file)return
    if(file.size>MAX_BYTES){setRefused('the file is larger than 5 MB');return}
    setRefused('');onUpload(file)
  }
  const problem=refused||error
  return <div className="rule-source">
    <Segmented large label={t('Where the rules are')} value={way} options={[['file',t('Upload a file')],...readable.length?[['project',t('From a project')] as [Way,string]]:[],['text',t('Paste text')]]} onChange={onWay}/>
    {problem&&<p className="form-error" role="alert">{t(problem)}</p>}
    {way==='file'&&<button type="button" className={`rule-drop${over?' over':''}`} onClick={()=>picker.current?.click()} onDragOver={e=>{e.preventDefault();setOver(true)}} onDragLeave={()=>setOver(false)} onDrop={e=>{e.preventDefault();setOver(false);upload(e.dataTransfer.files[0])}}>
      <UploadCloud size={26}/><strong>{t('Drop a document here, or choose one')}</strong><small>{t('Word (.docx), Markdown or text, such as AGENTS.md or .cursor/rules/*.mdc')}</small>
      <input ref={picker} type="file" hidden accept=".docx,.md,.mdc,.markdown,.txt" onClick={e=>e.stopPropagation()} onChange={e=>{upload(e.target.files?.[0]);e.target.value=''}}/></button>}
    {way==='project'&&<>
      <Select field label={t('Project')} value={from} options={readable.map(p=>[p.id,p.label])} onChange={setFrom}/>
      {waiting(files)?<Loading/>:files.error?<LoadError error={files.error} onRetry={files.reload}/>
      :files.data?.length?<ul className="rule-files">{files.data.map(path=><li key={path}><button type="button" onClick={()=>onProjectFile(from,path)}><code>{path}</code><ChevronRight size={14}/></button></li>)}</ul>
      :<p className="rule-hint">{t('No instruction files such as AGENTS.md or CLAUDE.md in its index. Folders like .claude and .cursor are not uploaded by clients; upload files from them here.')}</p>}</>}
    {way==='text'&&<div className="rule-paste"><textarea className="rule-input" rows={14} value={text} aria-label={t('Paste text')} aria-invalid={!!check.of('text')||undefined} placeholder={t('Paste a part of your guidelines')} onChange={e=>setText(e.target.value)}/><FieldError text={check.of('text')}/>
      <Button auto scale={.8} type="secondary" onClick={()=>{if(check.ok())onText(text)}}>{t('Split into rules')}</Button></div>}
  </div>
}

type Item=RuleDraft&{key:number;on:boolean;out:boolean}
const colour=(i:Item)=>`t-${i.problem&&!i.on?'warn':i.trigger}`

// Review shows the document and, joined to the lines they were taken from, the
// rules found in it.
function Review({doc,list,start,onBack,onDone,onNavigate}:{doc:Loaded;list:RuleList;start:Target;onBack:()=>void;onDone:()=>void;onNavigate:(path:string)=>void}){
  const {t,language}=useI18n()
  const [items,setItems]=useState<Item[]>(()=>doc.drafts.map((d,key)=>({...d,key,on:!d.problem,out:d.problem==='duplicate'})).sort((a,b)=>a.from-b.from))
  const [target,setTarget]=useState(start)
  const [editing,setEditing]=useState<Item|null>(null)
  const [hot,setHot]=useState(-1)
  const [paths,setPaths]=useState<Record<number,string>>({})
  const [width,setWidth]=useState(0)
  const [busy,setBusy]=useState('')
  const [published,setPublished]=useState(-1)
  const root=useRef<HTMLDivElement>(null)
  const lines=useMemo(()=>doc.text.split('\n'),[doc.text])
  const owner=useMemo(()=>{const out=new Map<number,Item>();for(const i of items)for(let n=i.from;n<=i.to;n++)if(!out.has(n)||out.get(n)!.out)out.set(n,i);return out},[items])
  const change=(key:number,update:Partial<Item>)=>setItems(cur=>cur.map(i=>i.key===key?{...i,...update}:i))
  useEffect(()=>{
    const el=root.current;if(!el)return
    const watch=new ResizeObserver(()=>setWidth(el.offsetHeight+el.offsetWidth*1e5))
    watch.observe(el)
    return()=>watch.disconnect()
  },[])
  useLayoutEffect(()=>{
    const svg=root.current?.querySelector('svg');if(!svg)return
    const box=svg.getBoundingClientRect(),next:Record<number,string>={}
    if(box.width)for(const i of items){
      const a=root.current!.querySelector(`[data-line="${i.from}"]`)?.getBoundingClientRect(),b=root.current!.querySelector(`[data-line="${Math.min(i.to,lines.length)}"]`)?.getBoundingClientRect(),row=root.current!.querySelector(`[data-item="${i.key}"]`)?.getBoundingClientRect()
      if(!a||!b||!row)continue
      const [y1,y2,z1,z2]=[a.top,b.bottom,row.top+7,row.bottom-7].map(y=>y-box.top),w=box.width
      next[i.key]=`M0 ${y1}C${w*.5} ${y1} ${w*.5} ${z1} ${w} ${z1}L${w} ${z2}C${w*.5} ${z2} ${w*.5} ${y2} 0 ${y2}Z`
    }
    setPaths(cur=>JSON.stringify(cur)===JSON.stringify(next)?cur:next)
  },[items,width,lines])
  const chosen=items.filter(i=>i.on),open=items.filter(i=>i.problem&&!i.on&&!i.out).length
  const publish=async(status:RuleStatus)=>{
    if(busy)return
    setBusy(status)
    try{
      await api('/api/v1/rules/import',{method:'POST',...jsonBody({...targetBody(target),status,rules:chosen.map(i=>({...cleanRule({...i,origin:i.origin||doc.name}),replace_id:i.problem==='conflict'?i.other:undefined})),source:doc.source&&{...doc.source,hash:doc.hash}})})
      setPublished(status==='active'?1:0);onDone()
    }catch(e){toast.error(e)}
    finally{setBusy('')}
  }
  const done=published>=0,back=doc.source&&target===`project:${doc.source.project}`?list.projects.find(p=>p.id===doc.source!.project)?.workspaces[0]:undefined
  const existing=new Map(list.rules.map(r=>[r.id,r]))
  return <>
    <PageHeader title={t(done?'Imported':'Check the import')} status={<span className="state">{doc.name}</span>} actions={done?<>
        <span className="rule-left">{chosen.length?t(published?'{n} rules are in force now':'{n} rules are kept as drafts',{n:chosen.length}):t('Noted: nothing to change')}</span>
        <Button auto scale={.7} type="secondary" onClick={()=>onNavigate(back?projectPath(back,'rules'):'rules')}>{t('Show rules')}</Button></>
      :<><span className="rule-left">{open?t('{n} need your decision',{n:open}):t('All checked')}</span>
        <Button auto scale={.7} disabled={!!busy} onClick={onBack}>{t('Another document')}</Button>
        {chosen.length>0&&<Button auto scale={.7} loading={busy==='draft'} disabled={!!busy} onClick={()=>void publish('draft')}>{t('Keep as drafts')}</Button>}
        {(chosen.length>0||doc.source)&&<Button auto scale={.7} type="secondary" loading={busy==='active'} disabled={!!busy} onClick={()=>void publish('active')}>{chosen.length?t('Publish {n}',{n:chosen.length}):t('Nothing to change')}</Button>}</>}/>
    {!done&&<div className="rule-target"><span>{t('For whom')}</span><TargetSelect list={list} value={target} onChange={setTarget}/></div>}
    {!done&&!doc.by_model&&<div className="page-hint"><Info size={14}/><span>{t('No language model answered, so the document was split at its headings. Check when each rule is given.')}</span></div>}
    {!done&&doc.partly&&<div className="page-hint"><Info size={14}/><span>{t('The language model did not get through the whole document, so the rest was split at its headings. Check when each rule is given.')}</span></div>}
    {!items.length?<p className="rule-hint">{t('No rules were found in this document.')}</p>
    :<div className={`rule-review${hot>=0&&!done?' hot':''}${done?' done':''}`} ref={root} onMouseLeave={()=>setHot(-1)}>
      <div className="rule-doc" onMouseOver={e=>{const line=(e.target as HTMLElement).closest<HTMLElement>('[data-line]');setHot(line?owner.get(Number(line.dataset.line))?.key??-1:-1)}}>{lines.map((line,i)=>{
        const n=i+1,item=owner.get(n),hit=items.find(v=>v.key===hot),on=!!hit&&n>=hit.from&&n<=hit.to,head=/^#+\s+/.test(line)
        return <p key={n} data-line={n} className={[item&&line.trim()&&!item.out?`mark ${colour(item)}`:'',on?'hi':'',head?'head':'',owner.get(n-1)!==item?'first':'',owner.get(n+1)!==item?'last':''].filter(Boolean).join(' ')||undefined}>{head?line.replace(/^#+\s+/,''):line||' '}</p>})}</div>
      <svg aria-hidden="true">{items.map(i=>paths[i.key]&&<path key={i.key} className={`${colour(i)}${i.out?' out':''}${hot===i.key?' hi':''}`} d={paths[i.key]}/>)}</svg>
      <div className="rule-found">{items.map(i=>{const other=i.other?existing.get(i.other):undefined;return <div key={i.key} data-item={i.key} className={`rule-row ${colour(i)}${i.out?' out':''}${hot===i.key?' hi':''}`} onMouseEnter={()=>setHot(i.key)} onFocus={()=>setHot(i.key)}>
        <button type="button" role="checkbox" aria-checked={i.on} aria-label={t('Import: {name}',{name:i.title})} className="rule-check" disabled={done||!complete(i)} onClick={()=>change(i.key,{on:!i.on,out:i.on})}><Check size={12}/></button>
        <div><b>{i.title}</b><small>{i.problem&&!i.on?<em>{i.note||t(i.problem==='vague'?'Too general for an agent to act on':i.problem==='duplicate'?'There is already such a rule':'An existing rule says something else')}{other&&`${language==='zh'?'：':': '}${other.title}`}</em>
          :<><em>{t(TRIGGERS[i.trigger][0])}</em>{[...(i.trigger==='files'?i.paths:i.trigger==='topic'?i.topics:[])||[],t(i.must?'Must':'Should')].map(v=>` · ${v}`).join('')}{i.problem==='conflict'&&other&&` · ${t('replaces "{name}"',{name:other.title})}`}</>}</small></div>
        {!done&&<span className="rule-row-act">{i.out?<button type="button" onClick={()=>change(i.key,i.problem?{out:false,on:i.problem!=='vague'}:{out:false,on:true})}>{t(i.problem==='duplicate'?'Import anyway':'Restore')}</button>
          :i.problem&&!i.on?<>{i.problem==='vague'?<button type="button" onClick={()=>setEditing(i)}>{t('Rewrite')}</button>:<button type="button" onClick={()=>change(i.key,{on:true})}>{t('Use the new one')}</button>}<button type="button" onClick={()=>change(i.key,{out:true})}>{t('Leave out')}</button></>
          :<button type="button" onClick={()=>setEditing(i)}>{t('Edit')}</button>}</span>}
      </div>})}</div>
    </div>}
    {editing&&<DraftEditor item={editing} onClose={()=>setEditing(null)} onSave={v=>{change(editing.key,{...v,on:true,out:false,...editing.problem==='vague'?{problem:undefined,note:undefined}:{}});setEditing(null)}}/>}
  </>
}

function DraftEditor({item,onClose,onSave}:{item:RuleDraft;onClose:()=>void;onSave:(v:RuleSettings)=>void}){
  const {t}=useI18n()
  const [value,setValue]=useState<RuleSettings>({title:item.title,body:item.body,trigger:item.trigger,must:item.must,paths:item.paths,topics:item.topics,reason:item.reason,origin:item.origin})
  const check=useCheck(ruleProblems(t,value))
  return <FormModal wide title={t('Edit rule')} text={item.note} submitLabel={t('Apply')} check={check} onClose={onClose} onSubmit={async()=>onSave(cleanRule(value))}><RuleFields value={value} check={check} onChange={setValue}/></FormModal>
}
