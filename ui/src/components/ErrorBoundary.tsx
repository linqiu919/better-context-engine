import React from 'react'
import { Button } from '@geist-ui/core'

type Props = {
  children: React.ReactNode
  resetKey?: string | number
  fallback?: (error: Error, reset: () => void) => React.ReactNode
}

type State = { error: Error | null }

// ErrorBoundary catches render/lazy-load failures so one broken widget or
// stale chunk never leaves the user staring at a blank white screen.
export class ErrorBoundary extends React.Component<Props, State> {
  state: State = { error: null }

  static getDerivedStateFromError(error: Error): State {
    return { error }
  }

  componentDidUpdate(prev: Props) {
    if (this.state.error && prev.resetKey !== this.props.resetKey) {
      this.setState({ error: null })
    }
  }

  reset = () => {
    this.setState({ error: null })
  }

  render() {
    const { error } = this.state
    if (!error) return this.props.children
    if (this.props.fallback) return this.props.fallback(error, this.reset)
    const zh = (document.documentElement.lang || '').startsWith('zh') || localStorage.getItem('bce-language') !== 'en'
    return (
      <div className="center" style={{ padding: 24, flexDirection: 'column', gap: 12, textAlign: 'center' }} role="alert">
        <strong>{zh ? '页面渲染出现异常' : 'Something went wrong'}</strong>
        <p className="form-error" style={{ margin: 0, maxWidth: 460 }}>{error.message || (zh ? '请重试或刷新页面。' : 'Please retry or reload the page.')}</p>
        <div style={{ display: 'flex', gap: 8 }}>
          <Button auto scale={0.75} onClick={this.reset}>{zh ? '重试' : 'Retry'}</Button>
          <Button auto scale={0.75} type="secondary" onClick={() => window.location.reload()}>{zh ? '刷新页面' : 'Reload'}</Button>
        </div>
      </div>
    )
  }
}
