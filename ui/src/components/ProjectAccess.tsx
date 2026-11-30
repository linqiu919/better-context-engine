import { Button } from '@geist-ui/core'
import type { AceProject } from '../types'
import { useI18n } from '../i18n'
import { useCopy } from '../hooks/useCopy'
import { agentPayload } from '../lib/projects'

export function ProjectAccess({project:p}:{project:AceProject}) {
  const {t}=useI18n()
  const [copied,copy]=useCopy()
  const git=p.source==='git'
  const request=`POST ${location.origin}/agents/codebase-retrieval\nAuthorization: Bearer <personal-ace-token>\nContent-Type: application/json\n\n${JSON.stringify(agentPayload(p,t('e.g. Where is authentication implemented?')),null,2)}`
  return <>
      <p className="settings-intro">{t('Use your personal ACE token from account settings. No local source checkout is required.')}</p>
      <p className="project-access-note">{t(git?'The repository ID always searches the latest published Git snapshot.':'This checkpoint searches the current MCP snapshot. After another upload, reopen HTTP access to copy the latest checkpoint.')}</p>
      {!git&&<p className="modal-hint">{t('MCP requests use the existing workspace protocol and update project activity. Keep the project and branch metadata in the example.')}</p>}
      <div className="git-detail-head"><strong className="project-access-label">{t('Request example')}</strong><Button auto scale={.7} disabled={!git&&!p.snapshot_id} onClick={()=>copy(request)}>{t(copied?'Copied':'Copy request')}</Button></div>
      {(git||p.snapshot_id)&&<pre className="git-code">{request}</pre>}
  </>
}
