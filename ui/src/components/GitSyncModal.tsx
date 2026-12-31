import { Fragment, useEffect, useState } from 'react'
import { Button, Input, Loading, Select } from '@geist-ui/core'
import { Check, Copy, RefreshCw } from '../icons'
import { api, jsonBody } from '../api'
import type { GitPolicy, GitProbeResult, ManagedGitSyncRun, ManagedProject, ProjectRow } from '../types'
import { useI18n } from '../i18n'
import { useCopy } from '../hooks/useCopy'
import { useResource } from '../hooks/useResource'
import { LoadError } from './LoadError'
import { Empty } from './Empty'
import { Pagination } from './Pagination'
import { siteBaseUrl } from '../site/mcpConfig'
import { compact, formatDate, projectLabel } from '../lib/format'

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

function formatDuration(ms: number) {
  if (!ms || ms < 1000) return `${Math.max(0, Math.round(ms || 0))}ms`
  if (ms < 60000) return `${(ms / 1000).toFixed(1)}s`
  const mins = Math.floor(ms / 60000)
  const secs = Math.round((ms % 60000) / 1000)
  return `${mins}m ${secs}s`
}

function triggerLabel(trigger: string, t: (k: string) => string) {
  switch (trigger) {
    case 'initial': return t('Initial')
    case 'manual': return t('Manual')
    case 'schedule': return t('Scheduled')
    case 'webhook': return t('Webhook')
    case 'settings': return t('Settings updated')
    case 'recovery': return t('Recovered')
    default: return trigger || '—'
  }
}

export function useGitProbe(params: {
  projectID?: string
  remoteURL: string
  authType: 'none' | 'pat'
  token: string
  hasCredential?: boolean
  onSuccess?: (res: GitProbeResult) => void
}) {
  const { t } = useI18n()
  const [probing, setProbing] = useState(false)
  const [result, setResult] = useState<GitProbeResult | null>(null)
  const [probeError, setProbeError] = useState('')
  const { projectID, remoteURL, authType, token, hasCredential, onSuccess } = params

  useEffect(() => {
    setResult(null)
    setProbeError('')
  }, [remoteURL, authType, token])

  const canProbe = Boolean(remoteURL.trim() && (authType === 'none' || token.trim() || hasCredential))

  const probe = async () => {
    if (probing || !canProbe) return
    setProbing(true)
    setProbeError('')
    try {
      const res = await api<GitProbeResult>('/api/v1/me/managed-projects/git/probe', {
        method: 'POST',
        ...jsonBody({
          project_id: projectID || '',
          remote_url: remoteURL.trim(),
          auth_type: authType,
          token: authType === 'pat' ? token.trim() : '',
        }),
      })
      setResult(res)
      onSuccess?.(res)
    } catch (err) {
      setResult(null)
      setProbeError(t((err as Error).message))
    } finally {
      setProbing(false)
    }
  }

  return { probing, result, probeError, canProbe, probe }
}

export function BranchField({
  value,
  onChange,
  branches,
  defaultBranch,
  truncated,
}: {
  value: string
  onChange: (v: string) => void
  branches: string[]
  defaultBranch?: string
  truncated?: boolean
}) {
  const { t } = useI18n()
  const [manual, setManual] = useState(false)
  useEffect(() => {
    if (branches.length > 0) setManual(false)
  }, [branches])

  const useDropdown = branches.length > 0 && !manual
  const options = value && !branches.includes(value) ? [value, ...branches] : branches

  return <div className="modal-field branch-field">
    <div className="branch-field-head">
      <span>{t('Branch')}</span>
      {branches.length > 0 && <button type="button" className="branch-mode-link" onClick={() => setManual(m => !m)}>
        {manual ? t('Choose from remote') : t('Enter manually')}
      </button>}
    </div>
    {useDropdown ? <>
      <Select width="100%" value={value} onChange={v => onChange(String(v))} aria-label={t('Branch')}>
        {options.map(b => <Select.Option key={b} value={b}>
          {b}{defaultBranch && b === defaultBranch ? ` (${t('default')})` : ''}
        </Select.Option>)}
      </Select>
      {truncated && <p className="modal-hint">{t('Showing the first 200 branches; switch to manual input if yours is not listed.')}</p>}
    </> : <Input crossOrigin="" width="100%" autoComplete="off" value={value} onChange={e => onChange(e.target.value)} aria-label={t('Branch')} />}
  </div>
}

export function GitProbeBar({
  probing,
  canProbe,
  result,
  error,
  onProbe,
}: {
  probing: boolean
  canProbe: boolean
  result: GitProbeResult | null
  error: string
  onProbe: () => void
}) {
  const { t } = useI18n()
  return <div className="probe-block">
    <div className="probe-bar">
      <Button auto scale={.7} ghost loading={probing} disabled={!canProbe || probing} onClick={onProbe}>{t('Test connection')}</Button>
      {result && <span className="probe-status ok">
        <Check size={13} />
        <span>{result.branches.length > 0
          ? (result.default_branch
            ? t('Connected: {n} branches (default: {branch})', { n: result.branches.length, branch: result.default_branch })
            : t('Connected: {n} branches', { n: result.branches.length }))
          : t('Connected (empty repository)')}</span>
      </span>}
    </div>
    {error && <p className="form-error">{error}</p>}
  </div>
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

function GitSyncHistoryPanel({ projectID, refresh }: { projectID: string; refresh: number }) {
  const { t, language } = useI18n()
  const [page, setPage] = useState(1)
  const [tick, setTick] = useState(0)
  const [opened, setOpened] = useState('')
  const pageSize = 8
  const list = useResource(() => api<{ runs: ManagedGitSyncRun[]; total: number; page: number; page_size: number }>(
    `/api/v1/me/managed-projects/${encodeURIComponent(projectID)}/sync-runs?page=${page}&page_size=${pageSize}`
  ), [projectID, page, tick, refresh])

  const statusPill = (status: string) => {
    if (status === 'success') return <span className="status-pill ok"><i className="status-dot ok" /><em>{t('Published')}</em></span>
    if (status === 'noop') return <span className="status-pill neutral"><i className="status-dot neutral" /><em>{t('No changes')}</em></span>
    return <span className="status-pill bad"><i className="status-dot bad" /><em>{t('Failed')}</em></span>
  }

  return <div className="sync-history-panel">
    <div className="sync-history-toolbar">
      <span className="modal-hint">{t('Shows the latest 100 remote Git sync runs for this project.')}</span>
      <Button auto scale={.62} ghost icon={<RefreshCw />} loading={list.loading} onClick={() => setTick(n => n + 1)}>{t('Refresh')}</Button>
    </div>
    {list.error && <LoadError error={list.error} onRetry={list.reload} />}
    {!list.data && !list.error ? <Loading /> : list.data && (list.data.runs.length === 0
      ? <Empty title={t('No sync history yet.')} text={t('Completed remote Git syncs will appear here with trigger, commit and duration.')} />
      : <>
        <div className="data-table-wrap sync-runs-wrap" role="region" tabIndex={0}>
          <table className="data-table fixed-table card-table sync-runs-table">
            <thead><tr>
              <th>{t('Time')}</th>
              <th>{t('Trigger')}</th>
              <th>{t('Status')}</th>
              <th>{t('Version')}</th>
              <th>{t('Files')}</th>
              <th className="num">{t('Duration')}</th>
            </tr></thead>
            <tbody>{list.data.runs.map(r => <Fragment key={r.id}>
              <tr>
                <td className="c-side">{formatDate(r.started_at, language)}</td>
                <td>{triggerLabel(r.trigger, t)}</td>
                <td className="c-main"><div className="cell-line">{statusPill(r.status)}{r.error && <button type="button" className="text-link strong" aria-expanded={opened === r.id} onClick={() => setOpened(opened === r.id ? '' : r.id)}>{t(opened === r.id ? 'Hide reason' : 'View reason')}</button>}</div></td>
                <td className="c-meta">
                  <span className="cell-line">
                    <span title={r.branch}>{r.branch || '—'}</span>
                    {r.commit && <code className="commit-sha" title={r.commit}>{r.commit.slice(0, 7)}</code>}
                  </span>
                </td>
                <td>{r.status === 'error' ? '—' : `${compact(r.files)}${r.uploaded > 0 ? ` (+${compact(r.uploaded)})` : ''}`}</td>
                <td className="mono-cell c-act">{formatDuration(r.duration_ms)}</td>
              </tr>
              {r.error && opened === r.id && <tr className="sync-run-err-row"><td colSpan={6}><span className="sync-run-err">{r.error}</span></td></tr>}
            </Fragment>)}</tbody>
          </table>
        </div>
        <Pagination total={list.data.total} page={page} onChange={setPage} size={pageSize} />
      </>)}
  </div>
}

export function GitSyncModal({
  project,
  policy,
  initialTab = 'settings',
  readOnly,
  refresh = 0,
  onClose,
  onSaved,
}: {
  project: ProjectRow
  policy?: GitPolicy
  initialTab?: 'settings' | 'history'
  /** The user may see the history but not the settings. */
  readOnly?: boolean
  refresh?: number
  onClose: () => void
  onSaved: (updated: ManagedProject) => void
}) {
  const { t } = useI18n()
  const git = project.git!
  const [tab, setTab] = useState<'settings' | 'history'>(initialTab)
  const [remoteURL, setRemoteURL] = useState(git.remote_url)
  const [branch, setBranch] = useState(project.branch || 'main')
  const [authType, setAuthType] = useState<'none' | 'pat'>(git.auth_type === 'pat' ? 'pat' : 'none')
  const [token, setToken] = useState('')
  const [interval, setInterval] = useState(git.sync_interval_min || 0)
  const [webhookAction, setWebhookAction] = useState<'keep' | 'enable' | 'rotate' | 'disable'>('keep')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  const gitProbe = useGitProbe({
    projectID: project.id,
    remoteURL,
    authType,
    token,
    hasCredential: git.has_credential,
    onSuccess: res => {
      if (res.branches.length > 0 && !res.branches.includes(branch) && res.default_branch) {
        setBranch(res.default_branch)
      }
    },
  })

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
  return <div className="modal-backdrop" onClick={cancel}><div className={`modal-card${tab === 'history' ? ' guide-modal' : ''}`} role="dialog" aria-modal="true" aria-label={t('Remote Git settings')} onClick={e => e.stopPropagation()}>
    <h3>{t('Remote Git settings')}</h3>
    <p className="modal-target">{projectLabel(project.name, project.branch)}</p>
    {!readOnly && <div className="purge-days scope-choice modal-mode-switch" role="tablist">
      <button type="button" role="tab" aria-selected={tab === 'settings'} className={tab === 'settings' ? 'active' : ''} onClick={() => setTab('settings')}>{t('Sync settings')}</button>
      <button type="button" role="tab" aria-selected={tab === 'history'} className={tab === 'history' ? 'active' : ''} onClick={() => setTab('history')}>{t('Sync history')}</button>
    </div>}
    {tab === 'history' ? <>
      <GitSyncHistoryPanel projectID={project.id || ''} refresh={refresh} />
      <div className="modal-actions"><Button auto scale={.8} type="secondary" onClick={cancel}>{t('Close')}</Button></div>
    </> : <form onSubmit={submit}>
      {git.status === 'error' && git.last_error && <p className="form-error">{t('Last sync failed')}: {git.last_error}</p>}
      <div className="modal-form">
        <div>
          <Input crossOrigin="" width="100%" autoComplete="off" value={remoteURL} onChange={e => setRemoteURL(e.target.value)}>{t('Repository URL')}</Input>
          <p className="modal-hint">{gitPolicyHint(policy, t)}</p>
        </div>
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
        <GitProbeBar probing={gitProbe.probing} canProbe={gitProbe.canProbe} result={gitProbe.result} error={gitProbe.probeError} onProbe={() => void gitProbe.probe()} />
        <BranchField value={branch} onChange={setBranch} branches={gitProbe.result?.branches || []} defaultBranch={gitProbe.result?.default_branch} truncated={gitProbe.result?.truncated} />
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
    </form>}
  </div></div>
}
