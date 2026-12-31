import { useEffect, useMemo, useState } from 'react'
import type { CodeCheck } from '../types'
import { codeRows, strokes, type CodeRow } from '../lib/memories'
import { prefersReducedMotion } from '../lib/motion'

const MINI_ROWS=12

function Strokes({rows,line,scale,width}:{rows:CodeRow[];line:number;scale:number;width:number}){
  const paths=useMemo(()=>strokes(rows,line,scale,width),[rows,line,scale,width])
  return <svg className="code-strokes" aria-hidden="true" viewBox={`0 0 ${width} ${rows.length*line}`} style={{height:`${rows.length*line/16}rem`}}>
    {(Object.entries(paths) as [CodeRow['mark'],string][]).map(([mark,d])=><path key={mark} className={mark||undefined} d={d}/>)}
  </svg>
}

// MiniCode is the shape of the code a memory is about, its own lines coloured.
export function MiniCode({at}:{at:CodeCheck}){
  const rows=useMemo(()=>codeRows(at).slice(0,MINI_ROWS),[at])
  return <span className="memory-mini"><Strokes rows={rows} line={7} scale={3.5} width={640}/></span>
}

// CodeView is that code to read. It opens up from the shape on the card; old
// has the lines as they were when the memory was confirmed.
export function CodeView({at,old,settled}:{at:CodeCheck;old?:string[]|null;settled:boolean}){
  const rows=useMemo(()=>codeRows(at,old),[at,old])
  const [packed,setPacked]=useState(()=>!prefersReducedMotion())
  useEffect(()=>{const timer=window.setTimeout(()=>setPacked(false),140);return()=>window.clearTimeout(timer)},[])
  return <div className={`memory-code${packed?' packed':''}${settled?' settled':''}`}>
    <span className="memory-path">{at.path}</span>
    {rows.length>0&&<div className="memory-lines" tabIndex={0} role="group" aria-label={at.path}><div>{rows.map((row,i)=><div key={i} className={`memory-line ${row.mark}`} style={{'--i':Math.min(i,20)} as React.CSSProperties}>
      <span className="no">{row.no}</span><Strokes rows={[{...row,mark:row.mark==='old'?'':row.mark}]} line={7} scale={3.5} width={640}/><pre>{row.text||' '}</pre></div>)}</div></div>}
    <i className="memory-beam"/>
  </div>
}
