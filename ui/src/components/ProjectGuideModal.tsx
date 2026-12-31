import { useEffect } from 'react'
import { Button } from '@geist-ui/core'
import type { ProjectRow } from '../types'
import { useI18n } from '../i18n'
import { useCopy } from '../hooks/useCopy'
import { TextSwap } from './TextSwap'
import { siteBaseUrl } from '../site/mcpConfig'
import { projectLabel } from '../lib/format'

// The server image ships bce-agent; CI runs it once per push to publish the
// checked-out tree. safe.directory lets git inside the container read the
// runner-owned checkout so .gitignore is honoured.
function workflowSnippet(base:string,id:string,branch:string){
  return `# .github/workflows/bce-publish.yml
name: BCE publish
on:
  push:
    branches: [${JSON.stringify(branch||'main')}]
jobs:
  publish:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Publish to BCE
        run: |
          docker run --rm -v "$PWD:/src" -w /src --entrypoint bce-agent \\
            -e BCE_TOKEN="\${{ secrets.BCE_TOKEN }}" \\
            -e GIT_CONFIG_COUNT=1 -e GIT_CONFIG_KEY_0=safe.directory -e GIT_CONFIG_VALUE_0='*' \\
            bifang1199/better-context-engine:latest \\
            --server ${JSON.stringify(base)} --project-id ${JSON.stringify(id)} --once --commit "$GITHUB_SHA"`
}

function curlSnippet(base:string,id:string){
  const payload=JSON.stringify({project_id:id,information_request:'Where is authentication implemented?'})
  return `curl -s ${JSON.stringify(`${base}/agents/codebase-retrieval`)} \\
  -H "Authorization: Bearer $BCE_TOKEN" \\
  -H "Content-Type: application/json" \\
  -d '${payload.replace(/'/g,"'\\''")}'`
}

// ProjectGuideModal shows how to feed and query one managed project: a CI
// workflow that pushes and publishes it, and an HTTP retrieval request.
// Tokens are never embedded; both snippets read BCE_TOKEN.
export function ProjectGuideModal({project,onClose}:{project:ProjectRow;onClose:()=>void}){
  const {t}=useI18n()
  const base=siteBaseUrl()
  const id=project.id||''
  const isGit=Boolean(project.git)
  const workflow=workflowSnippet(base,id,project.branch||'')
  const curl=curlSnippet(base,id)
  const webhookUrl=`${base}/webhooks/git/${encodeURIComponent(id)}`
  const [copiedId,copyId]=useCopy()
  const [copiedFlow,copyFlow]=useCopy()
  const [copiedCurl,copyCurl]=useCopy()
  const [copiedHook,copyHook]=useCopy()
  useEffect(()=>{const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape')onClose()};document.addEventListener('keydown',onKey);return()=>document.removeEventListener('keydown',onKey)},[onClose])
  return <div className="modal-backdrop" onClick={onClose}><div className="modal-card guide-modal" role="dialog" aria-modal="true" aria-label={t('Integration guide')} onClick={e=>e.stopPropagation()}>
    <h3>{t('Integration guide')}</h3>
    <p className="modal-target">{projectLabel(project.name,project.branch)}</p>
    <div className="guide-id">
      <span>{t('Project ID')}</span><code className="inline-code">{id}</code>
      <Button auto scale={.5} onClick={()=>copyId(id)}><TextSwap text={copiedId?t('Copied'):t('Copy')}/></Button>
    </div>
    {isGit?<>
      <ol className="guide-steps">
        <li>{t('BCE pulls this remote repository shallowly and publishes each new commit atomically. Retrieval keeps serving the previous version until a sync finishes.')}</li>
        <li>{t('In Settings › Access tokens, create an access token with the Search scope (optionally limited to this project) for your agents.')}</li>
        <li>{t('Agents query the published version over HTTP with project_id; the response names the snapshot and commit it searched.')}</li>
      </ol>
      {project.git?.has_webhook&&<div className="guide-id">
        <span>Webhook</span><code className="inline-code">{webhookUrl}</code>
        <Button auto scale={.5} onClick={()=>copyHook(webhookUrl)}><TextSwap text={copiedHook?t('Copied'):t('Copy')}/></Button>
      </div>}
      <div className="mcp-panel guide-panel">
        <div className="win-chrome"><i/><i/><i/><span>HTTP</span><Button auto scale={0.55} type="secondary" className="brand-btn" onClick={()=>copyCurl(curl)}><TextSwap text={copiedCurl?t('Copied'):t('Copy')}/></Button></div>
        <pre><code>{curl}</code></pre>
      </div>
      {project.git?.has_webhook&&<p className="modal-hint">{t('Supports GitHub / Gitea (X-Hub-Signature-256) and GitLab (X-Gitlab-Token) push webhooks. Rotate the secret in Remote Git settings if needed.')}</p>}
    </>:<>
      <ol className="guide-steps">
        <li>{t('In Settings › Access tokens, create an access token: one with the Push scope for pushing updates (save it as BCE_TOKEN in CI or your shell), one with the Search scope for your agents. Both can be limited to this project.')}</li>
        <li>{t('Add the workflow below or run bce-agent --once locally; every run uploads only changed files and publishes the new version atomically. Retrieval keeps serving the previous version until a publish succeeds.')}</li>
        <li>{t('Agents query the published version over HTTP with project_id; the response names the snapshot and commit it searched.')}</li>
      </ol>
      <div className="mcp-panel guide-panel">
        <div className="win-chrome"><i/><i/><i/><span>GitHub Actions</span><Button auto scale={0.55} type="secondary" className="brand-btn" onClick={()=>copyFlow(workflow)}><TextSwap text={copiedFlow?t('Copied'):t('Copy')}/></Button></div>
        <pre><code>{workflow}</code></pre>
      </div>
      <div className="mcp-panel guide-panel">
        <div className="win-chrome"><i/><i/><i/><span>HTTP</span><Button auto scale={0.55} type="secondary" className="brand-btn" onClick={()=>copyCurl(curl)}><TextSwap text={copiedCurl?t('Copied'):t('Copy')}/></Button></div>
        <pre><code>{curl}</code></pre>
      </div>
      <p className="modal-hint">{t('Works in any CI or local terminal: run bce-agent --once with --token, --project-id and --server (or BCE_TOKEN, BCE_PROJECT_ID, BCE_BASE_URL).')}</p>
    </>}
    <div className="modal-actions"><Button auto scale={.8} onClick={onClose}>{t('Close')}</Button></div>
  </div></div>
}
