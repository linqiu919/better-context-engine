import { useEffect, useRef, useState } from 'react'
import { api } from '../api'
import type { MemoryList, MemoryReview } from '../types'
import type { Resource } from './useResource'

export type MemoryTab='all'|'tidy'|'todo'|'archived'

// useMemoryBoard is what the buttons beside the title share with MemoryBoard.
// While memories are being organized it follows the progress; the suggestions
// show up together once the run is over.
export function useMemoryBoard({data,loading,setData,reload}:Resource<MemoryList>){
  const [shown,setShown]=useState<MemoryTab>('all')
  const [query,setQuery]=useState('')
  const [creating,setCreating]=useState(false)
  const [organizing,setOrganizing]=useState(false)
  const running=(data?.organize.reviews||[]).filter(r=>r.status==='running').map(r=>r.id).join()
  // Asking again while the list is on its way would discard that answer.
  const busy=useRef(false);busy.current=loading
  useEffect(()=>{
    if(!running)return
    const ids=running.split(',')
    let left=false
    const timer=window.setInterval(async()=>{
      if(document.hidden||busy.current)return
      try{
        const {reviews}=await api<{reviews:MemoryReview[]}>('/api/v1/memories/reviews')
        if(left||busy.current)return
        const now=new Map(reviews.map(r=>[r.id,r]))
        if(ids.some(id=>now.get(id)?.status!=='running'))reload()
        else setData(cur=>cur&&{...cur,organize:{...cur.organize,reviews:cur.organize.reviews.map(r=>now.get(r.id)||r)}})
      }catch{/* the next round tries again */}
    },2000)
    return()=>{left=true;window.clearInterval(timer)}
  },[running,reload,setData])
  // A run just started shows before the list is loaded again.
  const started=(review:MemoryReview)=>{
    setOrganizing(false);setShown('tidy')
    setData(cur=>cur&&{...cur,organize:{...cur.organize,left:Math.max(cur.organize.left-1,0),reviews:[review,...cur.organize.reviews.filter(r=>r.project_key!==review.project_key||r.team_id!==review.team_id)]}})
  }
  return {shown,setShown,query,setQuery,creating,setCreating,organizing,setOrganizing,started}
}
export type BoardState=ReturnType<typeof useMemoryBoard>
