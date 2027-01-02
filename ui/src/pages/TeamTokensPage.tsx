import { Loading } from '@geist-ui/core'
import { api } from '../api'
import type { ApiToken, ManagedProject, Team } from '../types'
import { teamApi } from '../components/TeamModals'
import { useResource, waiting } from '../hooks/useResource'
import { AccessTokensPanel } from './AccessTokensPanel'

export function TeamTokensPage({team}:{team:Team}){
  const tokens=useResource(()=>api<{tokens:ApiToken[]}>(teamApi(team.id,'/api-tokens')).then(v=>v.tokens),[team.id])
  const projects=useResource(()=>api<{projects:ManagedProject[]}>(`/api/v1/me/managed-projects?team=${encodeURIComponent(team.id)}`).then(v=>v.projects),[team.id])
  if(waiting(tokens,projects))return <Loading/>
  return <AccessTokensPanel team={team} tokens={tokens} projects={projects}/>
}
