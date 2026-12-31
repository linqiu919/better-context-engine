import { useState } from 'react'
import { Button, Select } from '@geist-ui/core'
import { api, jsonBody } from '../api'
import type { ProjectRow, Team } from '../types'
import { useI18n } from '../i18n'
import { rowApi } from '../lib/projects'
import { FormModal } from './FormModal'
import { Panel } from './Panel'
import { SettingRow } from './SettingRow'

// MoveProject shows which space the cloud branches of a project belong to, and
// moves them all into a team (one of targets) or, from a team, back to the
// person who does it.
export function MoveProject({name,rows,team,targets,onMoved}:{name:string;rows:ProjectRow[];team?:Team;targets:Team[];onMoved:()=>void}){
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
      onSubmit={async()=>{for(const p of rows)await api(`${rowApi(p)}/team`,{method:'PUT',...jsonBody({team_id:team?'':target})});onMoved()}}>
      {!team&&<div className="modal-field"><span>{t('Team')}</span>
        <Select width="100%" value={target} onChange={v=>setTarget(String(v))} aria-label={t('Team')}>{targets.map(v=><Select.Option key={v.id} value={v.id}>{v.name}</Select.Option>)}</Select></div>}
      <p className="modal-hint">{t(team?'CI and agents using the team’s tokens need one of your own tokens instead.':'CI and agents using your restricted tokens need a team token instead.')}</p>
    </FormModal>}
  </Panel>
}
