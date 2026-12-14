import { useEffect, useMemo, useState } from 'react'
import { Loading } from '@geist-ui/core'
import { Search, X } from '@geist-ui/icons'
import { api } from '../api'
import type { ProjectInspect } from '../types'
import { useI18n } from '../i18n'
import { useCopy } from '../hooks/useCopy'
import { usePaged } from '../hooks/usePaged'
import { useGlide } from '../hooks/useGlide'
import { TextSwap } from './TextSwap'
import { Pagination } from './Pagination'
import { LoadError } from './LoadError'
import { bytes, compact } from '../lib/format'

type SubView = 'dirs' | 'files'
type FileFilter = 'all' | 'noisy' | 'unembedded'

const REASON_KEY: Record<string, string> = {
  generated: 'Likely generated / build output',
  lockfile: 'Package lockfile',
  minified: 'Minified bundle or source map',
  large_data: 'Large data file',
}

const DIR_NOTE_KEY: Record<string, string> = {
  generated: 'generated',
  lockfile: 'lockfile',
  minified: 'minified',
  large_data: 'data dump',
}

export function ProjectFilesDrawer({
  project,
  branch,
  path,
  onClose,
}: {
  project: string
  branch?: string
  path?: string
  onClose: () => void
}) {
  const { t } = useI18n()
  const [data, setData] = useState<ProjectInspect | null>(null)
  const [error, setError] = useState('')
  const [reloadTick, setReloadTick] = useState(0)
  const [view, setView] = useState<SubView>('dirs')
  const [filter, setFilter] = useState<FileFilter>('all')
  const [query, setQuery] = useState('')
  const [copied, copy] = useCopy()
  const segGlide = useGlide<HTMLDivElement>('button', [view], { hover: false })

  const endpoint =
    path ??
    `/api/v1/me/ace-projects/${encodeURIComponent(project)}/files${branch ? `?branch=${encodeURIComponent(branch)}` : ''}`

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [onClose])

  useEffect(() => {
    const ac = new AbortController()
    setData(null)
    setError('')
    api<ProjectInspect>(endpoint, { signal: ac.signal })
      .then(res => {
        if (!ac.signal.aborted) {
          setData(res)
          if (res.directories.length <= 1 && res.files.length > 0) setView('files')
        }
      })
      .catch(e => {
        if (ac.signal.aborted || (e instanceof DOMException && e.name === 'AbortError')) return
        setError((e as Error).message)
      })
    return () => {
      ac.abort()
    }
  }, [endpoint, reloadTick])

  const filtered = useMemo(() => {
    if (!data) return []
    const q = query.trim().toLowerCase()
    return data.files.filter(f => {
      if (filter === 'noisy' && !f.noisy) return false
      if (filter === 'unembedded' && f.embedded_count >= f.chunk_count) return false
      if (q && !f.path.toLowerCase().includes(q)) return false
      return true
    })
  }, [data, filter, query])

  const { page, setPage, paged, total, size } = usePaged(filtered, 30)

  const coverage = data
    ? data.chunk_count > 0
      ? Math.floor((data.embedded_count / data.chunk_count) * 1000) / 10
      : 100
    : 0

  const hasIssues = Boolean(data && (data.noisy_files > 0 || data.unembedded_count > 0))
  const ignoreText = data?.ignore_patterns?.length
    ? `# .bceignore / .gitignore\n${data.ignore_patterns.join('\n')}`
    : ''

  const drillDir = (dirPath: string) => {
    setView('files')
    setFilter('all')
    setQuery(dirPath === './' ? '' : dirPath)
    setPage(1)
  }

  const jumpFilter = (next: FileFilter) => {
    setView('files')
    setFilter(next)
    setQuery('')
    setPage(1)
  }

  return (
    <div className="drawer-backdrop" onClick={onClose}>
      <aside
        className="files-drawer"
        role="dialog"
        aria-modal="true"
        aria-label={t('Indexed files')}
        onClick={e => e.stopPropagation()}
      >
        <header className="files-drawer-head">
          <div className="files-drawer-top">
            <div className="files-drawer-title">
              <div className="files-drawer-name">
                <h3>{project}</h3>
                {branch && <span className="files-drawer-branch">{branch}</span>}
              </div>
              {data && (
                <div className="files-drawer-meta">
                  <span>
                    <strong>{compact(data.file_count)}</strong> {t('files')}
                  </span>
                  <span>
                    <strong>{bytes(data.storage_bytes)}</strong> {t('storage')}
                  </span>
                  <span>
                    <strong>{coverage}%</strong> {t('vectorized')}
                  </span>
                </div>
              )}
            </div>
            <button
              type="button"
              className="drawer-close"
              onClick={onClose}
              title={t('Close')}
              aria-label={t('Close')}
            >
              <X size={15} />
            </button>
          </div>

          {hasIssues && data && (
            <div className="files-drawer-notice">
              <div className="files-drawer-notice-text">
                <i className="files-warn-dot" aria-hidden="true" />
                <span>
                  {data.noisy_files > 0 && (
                    <button type="button" className="files-link" onClick={() => jumpFilter('noisy')}>
                      {t('{n} likely redundant files', { n: data.noisy_files })}
                    </button>
                  )}
                  {data.noisy_files > 0 && (
                    <span className="files-muted"> ({bytes(data.noisy_bytes)})</span>
                  )}
                  {data.noisy_files > 0 && data.unembedded_count > 0 && ' · '}
                  {data.unembedded_count > 0 && (
                    <button type="button" className="files-link" onClick={() => jumpFilter('unembedded')}>
                      {t('{n} chunks pending vectors', { n: compact(data.unembedded_count) })}
                    </button>
                  )}
                </span>
              </div>
              {ignoreText && (
                <button
                  type="button"
                  className="files-copy-ignore"
                  onClick={() => void copy(ignoreText)}
                >
                  <TextSwap text={copied ? t('Copied .bceignore') : t('Copy ignore rules')} />
                </button>
              )}
            </div>
          )}
        </header>

        {!data && !error && (
          <div className="files-drawer-state">
            <Loading>{t('Loading indexed files…')}</Loading>
          </div>
        )}

        {error && (
          <div className="files-drawer-state">
            <LoadError error={error} onRetry={() => setReloadTick(n => n + 1)} />
          </div>
        )}

        {data && (
          <>
            <div className="files-drawer-bar">
              <div className="scope-switch glide" role="tablist" ref={segGlide.ref}>
                {segGlide.layer}
                <button
                  type="button"
                  role="tab"
                  aria-selected={view === 'dirs'}
                  className={view === 'dirs' ? 'active' : ''}
                  onClick={() => setView('dirs')}
                >
                  {t('Directories')}
                </button>
                <button
                  type="button"
                  role="tab"
                  aria-selected={view === 'files'}
                  className={view === 'files' ? 'active' : ''}
                  onClick={() => setView('files')}
                >
                  {t('File list')}
                </button>
              </div>

              {view === 'files' ? (
                <div className="files-controls">
                  <label className="table-search files-search">
                    <Search size={13} />
                    <input
                      value={query}
                      onChange={e => {
                        setQuery(e.target.value)
                        setPage(1)
                      }}
                      placeholder={t('Filter by path')}
                      aria-label={t('Filter by path')}
                    />
                  </label>
                  <select
                    className="files-select"
                    value={filter}
                    aria-label={t('Filter files')}
                    onChange={e => {
                      setFilter(e.target.value as FileFilter)
                      setPage(1)
                    }}
                  >
                    <option value="all">{t('All')}</option>
                    <option value="noisy">{t('Redundant')}</option>
                    <option value="unembedded">{t('Pending vectors')}</option>
                  </select>
                </div>
              ) : (
                <span className="files-bar-hint">{t('Click a directory to inspect its files')}</span>
              )}
            </div>

            <div className="files-drawer-body">
              {view === 'dirs' ? (
                data.directories.length === 0 ? (
                  <div className="files-drawer-empty">{t('No indexed files in this snapshot.')}</div>
                ) : (
                  <div className="files-list">
                    {data.directories.map(d => {
                      const pct =
                        data.storage_bytes > 0
                          ? Math.max(2, Math.round((d.size_bytes / data.storage_bytes) * 100))
                          : 0
                      return (
                        <button
                          key={d.path}
                          type="button"
                          className="files-dir-row"
                          onClick={() => drillDir(d.path)}
                        >
                          <div className="files-dir-top">
                            <span className="files-path">
                              {d.path}
                              {d.noisy && d.note && (
                                <em className="files-warn-tag"> · {t(DIR_NOTE_KEY[d.note] || d.note)}</em>
                              )}
                            </span>
                            <span className="files-dir-nums">
                              <strong>{bytes(d.size_bytes)}</strong>
                              <span>{t('{n} files', { n: compact(d.file_count) })}</span>
                            </span>
                          </div>
                          <div className="files-bar-track">
                            <div
                              className={`files-bar-fill${d.noisy ? ' warn' : ''}`}
                              style={{ width: `${pct}%` }}
                            />
                          </div>
                        </button>
                      )
                    })}
                  </div>
                )
              ) : filtered.length === 0 ? (
                <div className="files-drawer-empty">{t('No files match the current filter.')}</div>
              ) : (
                <div className="files-list">
                  {paged.map(f => {
                    const missing = Math.max(0, f.chunk_count - f.embedded_count)
                    return (
                      <div key={f.path} className="files-file-row">
                        <div className="files-file-main">
                          <span className="files-path" title={f.path}>
                            {f.path}
                          </span>
                          {f.noisy && f.noise_reason && (
                            <span className="files-file-note">
                              {t(REASON_KEY[f.noise_reason] || f.noise_reason)}
                            </span>
                          )}
                        </div>
                        <div className="files-file-nums">
                          <span>{bytes(f.size_bytes)}</span>
                          <span className={missing > 0 ? 'files-status warn' : 'files-status'}>
                            {missing > 0
                              ? t('{n} pending', { n: missing })
                              : f.chunk_count > 0
                                ? t('Ready')
                                : '—'}
                          </span>
                        </div>
                      </div>
                    )
                  })}
                </div>
              )}
            </div>

            {view === 'files' && total > size && (
              <div className="files-drawer-foot">
                <Pagination total={total} page={page} onChange={setPage} size={size} />
              </div>
            )}
          </>
        )}
      </aside>
    </div>
  )
}
