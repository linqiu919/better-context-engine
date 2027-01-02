import { useMemo, useState } from 'react'
import type { CodeCheck, ProjectMemory } from '../types'
import { useI18n } from '../i18n'
import { KINDS, codeRows, notice, strokes, type CodeRow } from '../lib/memories'

// Sizes in px at the designed font size; everything is placed in rem.
const FILE=300,NODE=318,NODE_H=50,STEP=60,LINE=4.2,NAME=20,ROWS=12
const rem=(v:number)=>`${v/16}rem`
export const MAP_MIN=860

type Place={memory:ProjectMemory;at:CodeCheck}
type File={key:string;path:string;project:string;places:Place[];rows:Map<number,CodeRow&{kind?:string}>}
type Node={memory:ProjectMemory;left:boolean;y:number}
type Band={memory:ProjectMemory;changed:boolean;from:number;to:number}

function layout(memories:ProjectMemory[],width:number){
  const files=new Map<string,File>(),home=new Map<string,string>()
  for(const memory of memories)for(const place of memory.check?.anchors||memory.anchors||[]){
    const at:CodeCheck={state:'same',...place},key=`${memory.project_id||memory.project_key}:${at.path}`
    const file:File=files.get(key)||{key,path:at.path,project:memory.project,places:[],rows:new Map()}
    files.set(key,file);file.places.push({memory,at})
    if(!home.has(memory.id))home.set(memory.id,key)
    for(let no=at.start;no<=Math.min(at.end,at.start+ROWS-1);no++)if(!file.rows.has(no))file.rows.set(no,{no,text:'',mark:''})
    for(const row of codeRows(at)){const before=file.rows.get(row.no!);if(!before?.mark)file.rows.set(row.no!,{...row,kind:row.mark?memory.kind:undefined})}
  }
  const nodeW=Math.min(NODE,(width-FILE)/2-60),edge=(width-FILE)/2
  const nodes:Node[]=[],shapes:{file:File;top:number;height:number;strokes:{kind:string;d:string}[];bands:Band[]}[]=[]
  const ribbons:{memory:ProjectMemory;changed:boolean;left:boolean;d:string}[]=[]
  let top=0,left=true
  for(const file of files.values()){
    const own=[...new Set(file.places.map(p=>p.memory))].filter(m=>home.get(m.id)===file.key)
    // Each row keeps its distance to the next; a gap stands for what is between.
    const rows=[...file.rows.values()].sort((a,b)=>a.no!-b.no!),y=new Map<number,number>()
    let at=0
    rows.forEach((row,i)=>{if(i&&row.no!-rows[i-1].no!>1)at+=1.5;y.set(row.no!,at*LINE);at++})
    const code=at*LINE,sides:[ProjectMemory[],ProjectMemory[]]=[[],[]]
    for(const m of own){sides[left?0:1].push(m);left=!left}
    const height=Math.max(NAME+code,Math.max(sides[0].length,sides[1].length)*STEP-10),start=top+(height-NAME-code)/2
    const bands:Band[]=file.places.map(({memory,at:place})=>{
      const inside=rows.filter(r=>r.no!>=place.start&&r.no!<=place.end).map(r=>y.get(r.no!)!)
      return {memory,changed:place.state!=='same',from:NAME+Math.min(...inside),to:NAME+Math.max(...inside)+LINE}
    })
    sides.forEach((side,i)=>side.forEach((memory,n)=>nodes.push({memory,left:i===0,y:top+height/2-(side.length*STEP-10)/2+n*STEP})))
    const lines:Record<string,string>={}
    rows.forEach(row=>{for(const [mark,d] of Object.entries(strokes([row],LINE,2.7,FILE-14))){const kind=mark==='new'?'new':row.kind||'';lines[kind]=(lines[kind]||'')+d.replace(/M([\d.]+) [\d.]+/g,`M$1 ${(y.get(row.no!)!+LINE/2).toFixed(1)}`)}})
    shapes.push({file,top:start,height:NAME+code,strokes:Object.entries(lines).map(([kind,d])=>({kind,d})),bands})
    top+=height+26
  }
  const of=new Map(nodes.map(n=>[n.memory.id,n]))
  for(const s of shapes)for(const b of s.bands){
    const node=of.get(b.memory.id);if(!node)continue
    const x=node.left?nodeW:width-nodeW,to=node.left?edge:width-edge,mid=(x+to)/2,a=node.y+8,z=node.y+NODE_H-8,p=s.top+b.from,q=s.top+b.to
    ribbons.push({memory:b.memory,changed:b.changed,left:node.left,d:`M${x} ${a}C${mid} ${a} ${mid} ${p} ${to} ${p}L${to} ${q}C${mid} ${q} ${mid} ${z} ${x} ${z}Z`})
  }
  return {nodes,shapes,ribbons,nodeW,edge,height:Math.max(top-26,0),free:memories.filter(m=>!home.has(m.id))}
}

// MemoryMap puts the files memories are about in the middle and ties each
// memory to its lines.
export function MemoryMap({memories,width,project,opened,onOpen}:{memories:ProjectMemory[];width:number;project:boolean;opened?:string;onOpen:(id:string)=>void}){
  const {t}=useI18n()
  const [hot,setHot]=useState('')
  const map=useMemo(()=>layout(memories,width),[memories,width])
  const lit=(on:boolean)=>on?' hi':''
  const node=(m:ProjectMemory,style?:React.CSSProperties)=>{
    const up=notice(m)
    return <button key={m.id} type="button" data-item={m.id} className={`memory-node k-${m.kind}${lit(hot===m.id)}${opened===m.id?' open':''}`} style={style} aria-expanded={opened===m.id}
      onClick={()=>onOpen(m.id)} onMouseEnter={()=>setHot(m.id)} onMouseLeave={()=>setHot('')} onFocus={()=>setHot(m.id)} onBlur={()=>setHot('')}>
      <b>{m.title}</b><small><em>{t(KINDS[m.kind][0])}</em>{up?<span className={up.todo?'warn':''}>{t(up.text)}</span>:<span>{m.uses?t('Given {n} times',{n:m.uses.toLocaleString('en')}):t('Never given')}</span>}</small></button>
  }
  return <>
    {map.shapes.length>0&&<div className={`memory-map${hot&&!map.free.some(m=>m.id===hot)?' hot':''}`} style={{height:rem(map.height)}}>
      <svg className="memory-ribbons" aria-hidden="true" viewBox={`0 0 ${width} ${map.height}`}>{map.ribbons.map((r,i)=><path key={i} className={`k-${r.memory.kind}${r.left?'':' right'}${r.changed?' changed':''}${lit(hot===r.memory.id)}`} d={r.d}/>)}</svg>
      {map.shapes.map(({file,top,height,strokes:lines,bands})=><div key={file.key} className={`memory-file${lit(bands.some(b=>b.memory.id===hot))}`} style={{left:rem(map.edge),top:rem(top),width:rem(FILE),height:rem(height)}}>
        <span className="memory-path" title={project?file.path:`${file.project} · ${file.path}`}>{file.path}</span>
        <svg aria-hidden="true" viewBox={`0 0 ${FILE} ${height}`}>
          {bands.map((b,i)=><rect key={i} className={`k-${b.memory.kind}${b.changed?' changed':''}${lit(hot===b.memory.id)}`} x={0} y={b.from} width={FILE} height={b.to-b.from}/>)}
          <g transform={`translate(12 ${NAME})`}>{lines.map(l=><path key={l.kind} className={l.kind==='new'?'new':l.kind?`in k-${l.kind}`:''} d={l.d}/>)}</g>
        </svg></div>)}
      {map.nodes.map(n=>node(n.memory,{[n.left?'left':'right']:0,top:rem(n.y),width:rem(map.nodeW)}))}
    </div>}
    {map.free.length>0&&<section className="memory-free"><h2>{t('Not about certain code')}</h2><div>{map.free.map(m=>node(m))}</div></section>}
  </>
}
