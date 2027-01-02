import { useState } from 'react'
import { Select } from './Select'
import { Button } from './Button'
import { api, jsonBody } from '../api'
import type { ProjectRow, Team } from '../types'
import { useI18n } from '../i18n'
import { rowApi } from '../lib/projects'
import { FormModal } from './FormModal'
import { Panel } from './Panel'
import { SettingRow } from './SettingRow'

// MoveProject shows which space the cloud branches of a project belong to, and
// moves them all into a team (one of targets) or, from a team, back to the
// person who does it. onChanged tells that only some of them have moved.
export function MoveProject({name,rows,team,targets,onChanged,onMoved}:{name:string;rows:ProjectRow[];team?:Team;targets:Team[];onChanged:()=>void;onMoved:()=>void}){
  const {t}=useI18n()
  const [open,setOpen]=useState(false)
  const [target,setTarget]=useState(targets[0]?.id||'')
  const next=targets.find(v=>v.id===target)
  const action=t(team?'Move out of the team':'Move to a team')
  return <Panel title={t('Space')} flush>
    <SettingRow inline label={team?team.name:t('Personal space')} hint={team?t('Its {n} members can view and search the code.',{n:team.members}):t('Only you can view and search the cloud project.')}>
      <Button auto scale={.7} onClick={()=>setOpen(true)}>{action}</Button></SettingRow>
    {open&&<FormModal title={action} target={name} submitLabel={t('Move')} onClose={()=>setOpen(false)}
      text={team?t('It becomes your own project. The other members and the team’s tokens can no longer reach it; its storage counts toward yours.')
        :t('The {n} members of {team} will be able to view and search its code. Its storage counts toward the team.',{n:next?.members||0,team:next?.name||''})}
      onSubmit={async()=>{let moved=0;try{for(const p of rows){await api(`${rowApi(p)}/team`,{method:'PUT',...jsonBody({team_id:team?'':target})});moved++}}catch(e){if(moved)onChanged();throw e}onMoved()}}>
      {!team&&<div className="modal-field"><span>{t('Team')}</span>
        <Select field label={t('Team')} value={target} options={targets.map(v=>[v.id,v.name])} onChange={setTarget}/></div>}
      <p className="modal-hint">{t(team?'CI and agents using the team’s tokens need one of your own tokens instead.':'CI and agents using your restricted tokens need a team token instead.')}</p>
    </FormModal>}
  </Panel>
}
