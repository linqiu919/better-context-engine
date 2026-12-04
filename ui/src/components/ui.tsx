import React, { useState } from 'react'
import { Eye, EyeOff, X } from '@geist-ui/icons'

// Lightweight, zero-dependency UI primitives replacing @geist-ui/core while
// preserving the exact Geist/BCE neutral-paper aesthetic, class contracts
// (.btn, .icon, root <div> for Input/Select) and keyboard accessibility.

export type ButtonProps = Omit<React.ButtonHTMLAttributes<HTMLButtonElement>, 'type'> & {
  auto?: boolean
  scale?: number
  type?: 'default' | 'secondary' | 'error'
  ghost?: boolean
  loading?: boolean
  htmlType?: 'button' | 'submit' | 'reset'
  icon?: React.ReactNode
  width?: string | number
}

export function Button({
  auto,
  scale = 1,
  type = 'default',
  ghost,
  loading,
  disabled,
  htmlType = 'button',
  icon,
  width,
  className = '',
  style,
  children,
  ...rest
}: ButtonProps) {
  const cls = [
    'btn',
    `btn-${type}`,
    ghost ? 'btn-ghost' : '',
    auto ? 'btn-auto' : '',
    loading ? 'btn-loading' : '',
    className,
  ].filter(Boolean).join(' ')
  const mergedStyle: React.CSSProperties = {
    '--btn-scale': String(scale),
    ...(width !== undefined ? { width } : null),
    ...style,
  } as React.CSSProperties
  return (
    <button
      type={htmlType}
      className={cls}
      disabled={disabled || loading}
      style={mergedStyle}
      {...rest}
    >
      {loading
        ? <span className="bce-dots" aria-hidden="true"><i /><i /><i /></span>
        : icon ? <span className="icon" aria-hidden="true">{icon}</span> : null}
      {children !== undefined && children !== null && <span className="btn-text">{children}</span>}
    </button>
  )
}

export type InputProps = Omit<React.InputHTMLAttributes<HTMLInputElement>, 'size' | 'width'> & {
  scale?: number
  width?: string | number
  clearable?: boolean
  crossOrigin?: string
  children?: React.ReactNode
}

function InputBase({
  scale = 1,
  width,
  clearable,
  crossOrigin: _crossOrigin,
  children,
  className = '',
  style,
  value,
  onChange,
  type = 'text',
  ...rest
}: InputProps & { trailing?: React.ReactNode }) {
  const { trailing, ...inputProps } = rest
  const hasValue = value !== undefined && value !== null && String(value).length > 0
  const clear = () => {
    if (!onChange) return
    const synthetic = {
      target: { value: '' },
      currentTarget: { value: '' },
    } as React.ChangeEvent<HTMLInputElement>
    onChange(synthetic)
  }
  const wrapStyle: React.CSSProperties = {
    '--input-scale': String(scale),
    ...(width !== undefined ? { width } : null),
    ...style,
  } as React.CSSProperties
  return (
    <div className={`bce-input-field ${className}`.trim()} style={width !== undefined ? { width } : undefined}>
      {children && <label className="bce-input-label">{children}</label>}
      <div className="bce-input-wrap" style={wrapStyle}>
        <input type={type} value={value} onChange={onChange} {...inputProps} />
        {clearable && hasValue && (
          <button type="button" className="bce-input-action" onClick={clear} aria-label="Clear" tabIndex={-1}>
            <X size={13} />
          </button>
        )}
        {trailing}
      </div>
    </div>
  )
}

function PasswordInput(props: InputProps) {
  const [visible, setVisible] = useState(false)
  return (
    <InputBase
      {...props}
      type={visible ? 'text' : 'password'}
      trailing={(
        <button
          type="button"
          className="bce-input-action"
          onClick={() => setVisible(v => !v)}
          aria-label={visible ? 'Hide password' : 'Show password'}
          tabIndex={-1}
        >
          {visible ? <EyeOff size={14} /> : <Eye size={14} />}
        </button>
      )}
    />
  )
}

export const Input = Object.assign(
  function Input(props: InputProps) { return <InputBase {...props} /> },
  { Password: PasswordInput },
)

export type SelectProps = {
  value?: string
  onChange?: (value: string) => void
  width?: string | number
  className?: string
  disabled?: boolean
  'aria-label'?: string
  children?: React.ReactNode
}

function SelectOption({ value, disabled, children }: { value: string; disabled?: boolean; children?: React.ReactNode }) {
  return <option value={value} disabled={disabled}>{children}</option>
}

export const Select = Object.assign(
  function Select({ value, onChange, width, className = '', disabled, 'aria-label': ariaLabel, children }: SelectProps) {
    return (
      <div className={`bce-select-wrap ${className}`.trim()} style={width !== undefined ? { width } : undefined}>
        <select
          className="bce-select"
          value={value}
          disabled={disabled}
          aria-label={ariaLabel}
          onChange={e => onChange?.(e.target.value)}
        >
          {children}
        </select>
        <svg className="bce-select-chevron" width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
          <polyline points="6 9 12 15 18 9" />
        </svg>
      </div>
    )
  },
  { Option: SelectOption },
)

export function Loading({ children, className = '' }: { children?: React.ReactNode; className?: string }) {
  return (
    <span className={`bce-loading ${className}`.trim()} role="status">
      <span className="bce-dots" aria-hidden="true"><i /><i /><i /></span>
      {children && <span className="bce-loading-text">{children}</span>}
    </span>
  )
}
