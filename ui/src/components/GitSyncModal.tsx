import { useEffect, useState } from 'react'
import { Button, Input, Select } from '@geist-ui/core'
import { Check, Copy } from '@geist-ui/icons'
import { api, jsonBody } from '../api'
import type { GitPolicy, ManagedProject, ProjectRow } from '../types'
import { useI18n } from '../i18n'
import { useCopy } from '../hooks/useCopy'
import { siteBaseUrl } from '../site/mcpConfig'
import { projectLabel } from '../lib/format'

export const SYNC_INTERVALS = [0, 60, 360, 1440]

export function syncIntervalLabel(min: number, t: (k: string, v?: Record<string, string | number>) => string) {
  if (min <= 0) return t('Manual / Webhook only')
  if (min === 60) return t('Every hour')
  if (min === 360) return t('Every 6 hours')
  if (min === 1440) return t('Daily')
  return t('Every {n} minutes', { n: min })
}

export function gitPolicyHint(policy: GitPolicy | undefined, t: (k: string) => string) {
  if (!policy) return t('Supports https:// repository URLs.')
  const parts: string[] = []
  parts.push(policy.allow_http ? t('Supports http:// and https:// URLs.') : t('Supports https:// repository URLs.'))
  if (policy.allow_private_hosts) parts.push(t('Internal IP and private hosts are allowed.'))
  if (policy.allowed_hosts.length) parts.push(`${t('Allowed hosts')}: ${policy.allowed_hosts.join(', ')}`)
  return parts.join(' ')
}

export function WebhookRevealModal({ projectID, projectTitle, secret, onClose }: { projectID: string; projectTitle: string; secret: string; onClose: () => void }) {
  const { t } = useI18n()
  const url = `${siteBaseUrl()}/webhooks/git/${encodeURIComponent(projectID)}`
  const [copiedUrl, copyUrl] = useCopy()
  const [copiedSecret, copySecret] = useCopy()
  return <div className="modal-backdrop"><div className="modal-card" role="dialog" aria-modal="true" aria-label={t('Webhook credentials')}>
    <h3>{t('Webhook credentials')}</h3>
    <p className="modal-target">{projectTitle}</p>
    <p className="modal-text">{t('This webhook secret is shown only once. Add the URL and secret to your Git repository webhook settings (GitHub / Gitea / GitLab push events).')}</p>
    <div className="modal-form">
      <div className="modal-field">
        <span>{t('Webhook URL')}</span>
        <div className="token-row token-reveal">
          <code className="inline-code">{url}</code>
          <button type="button" className="icon-button" onClick={() => copyUrl(url)} aria-label={t('Copy')} title={t(copiedUrl ? 'Copied' : 'Copy')}>{copiedUrl ? <Check size={14} /> : <Copy size={14} />}</button>
          {copiedUrl && <small className="token-copied">{t('Copied')}</small>}
        </div>
      </div>
      <div className="modal-field">
        <span>{t('Webhook secret')}</span>
        <div className="token-row token-reveal">
          <code className="inline-code">{secret}</code>
          <button type="button" className="icon-button" onClick={() => copySecret(secret)} aria-label={t('Copy')} title={t(copiedSecret ? 'Copied' : 'Copy')}>{copiedSecret ? <Check size={14} /> : <Copy size={14} />}</button>
          {copiedSecret && <small className="token-copied">{t('Copied')}</small>}
        </div>
      </div>
    </div>
    <div className="modal-actions"><Button auto scale={.8} type="secondary" onClick={onClose}>{t('Done')}</Button></div>
  </div></div>
}

export function GitSyncModal({ project, policy, onClose, onSaved }: { project: ProjectRow; policy?: GitPolicy; onClose: () => void; onSaved: (updated: ManagedProject) => void }) {
  const { t } = useI18n()
  const git = project.git!
  const [remoteURL, setRemoteURL] = useState(git.remote_url)
  const [branch, setBranch] = useState(project.branch || 'main')
  const [authType, setAuthType] = useState<'none' | 'pat'>(git.auth_type === 'pat' ? 'pat' : 'none')
  const [token, setToken] = useState('')
  const [interval, setInterval] = useState(git.sync_interval_min || 0)
  const [webhookAction, setWebhookAction] = useState<'keep' | 'enable' | 'rotate' | 'disable'>('keep')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape' && !busy) onClose() }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [busy, onClose])
  const cancel = () => { if (!busy) onClose() }
  const canSave = Boolean(remoteURL.trim() && branch.trim() && (authType === 'none' || git.has_credential || token.trim()))
  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (busy || !canSave) return
    setBusy(true); setError('')
    try {
      const updated = await api<ManagedProject>(`/api/v1/me/managed-projects/${encodeURIComponent(project.id || '')}/git`, {
        method: 'PATCH',
        ...jsonBody({
          branch: branch.trim(),
          remote_url: remoteURL.trim(),
          auth_type: authType,
          token: authType === 'pat' ? token.trim() : '',
          clear_credential: authType === 'none',
          sync_interval_min: interval,
          enable_webhook: webhookAction === 'enable',
          rotate_webhook_secret: webhookAction === 'rotate',
          disable_webhook: webhookAction === 'disable',
        }),
      })
      onSaved(updated)
    } catch (err) {
      setError(t((err as Error).message))
      setBusy(false)
    }
  }
  return <div className="modal-backdrop" onClick={cancel}><form className="modal-card" role="dialog" aria-modal="true" aria-label={t('Remote Git settings')} onClick={e => e.stopPropagation()} onSubmit={submit}>
    <h3>{t('Remote Git settings')}</h3>
    <p className="modal-target">{projectLabel(project.name, project.branch)}</p>
    {git.status === 'error' && git.last_error && <p className="form-error">{t('Last sync failed')}: {git.last_error}</p>}
    <div className="modal-form">
      <div>
        <Input crossOrigin="" width="100%" autoComplete="off" value={remoteURL} onChange={e => setRemoteURL(e.target.value)}>{t('Repository URL')}</Input>
        <p className="modal-hint">{gitPolicyHint(policy, t)}</p>
      </div>
      <Input crossOrigin="" width="100%" autoComplete="off" value={branch} onChange={e => setBranch(e.target.value)}>{t('Branch')}</Input>
      <div className="modal-field">
        <span>{t('Authentication')}</span>
        <div className="purge-days scope-choice" role="group">
          <button type="button" className={authType === 'none' ? 'active' : ''} aria-pressed={authType === 'none'} onClick={() => setAuthType('none')}>{t('Public repository')}</button>
          <button type="button" className={authType === 'pat' ? 'active' : ''} aria-pressed={authType === 'pat'} onClick={() => setAuthType('pat')}>{t('Access token (PAT)')}</button>
        </div>
      </div>
      {authType === 'pat' && <div>
        <Input.Password crossOrigin="" width="100%" autoComplete="new-password" placeholder={git.has_credential ? t('Leave empty to keep stored token') : t('Read-only personal access token')} value={token} onChange={e => setToken(e.target.value)}>{t('Access token')}</Input.Password>
        <p className="modal-hint">{t('Encrypted at rest and scoped to this repository origin only.')}</p>
      </div>}
      <div className="modal-field">
        <span>{t('Auto sync')}</span>
        <Select width="100%" value={String(interval)} onChange={v => setInterval(Number(v))} aria-label={t('Auto sync')}>
          {SYNC_INTERVALS.map(m => <Select.Option key={m} value={String(m)}>{syncIntervalLabel(m, t)}</Select.Option>)}
        </Select>
      </div>
      <div className="modal-field">
        <span>Webhook</span>
        <div className="purge-days scope-choice" role="group">
          <button type="button" className={webhookAction === 'keep' ? 'active' : ''} aria-pressed={webhookAction === 'keep'} onClick={() => setWebhookAction('keep')}>{git.has_webhook ? t('Keep current') : t('Off')}</button>
          {git.has_webhook
            ? <><button type="button" className={webhookAction === 'rotate' ? 'active' : ''} aria-pressed={webhookAction === 'rotate'} onClick={() => setWebhookAction('rotate')}>{t('Rotate secret')}</button>
              <button type="button" className={webhookAction === 'disable' ? 'active' : ''} aria-pressed={webhookAction === 'disable'} onClick={() => setWebhookAction('disable')}>{t('Disable')}</button></>
            : <button type="button" className={webhookAction === 'enable' ? 'active' : ''} aria-pressed={webhookAction === 'enable'} onClick={() => setWebhookAction('enable')}>{t('Enable')}</button>}
        </div>
      </div>
    </div>
    {error && <p className="form-error">{error}</p>}
    <div className="modal-actions"><Button auto scale={.8} onClick={cancel} disabled={busy}>{t('Cancel')}</Button><Button auto scale={.8} type="secondary" htmlType="submit" loading={busy} disabled={!canSave}>{t('Save')}</Button></div>
  </form></div>
}
