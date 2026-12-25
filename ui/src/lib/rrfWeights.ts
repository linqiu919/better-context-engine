import type { RRFWeights } from '../types'

export type RRFWeightKey = keyof RRFWeights
export type RRFWeightDraft = Record<RRFWeightKey, string>

export const DEFAULT_RRF_DRAFT: RRFWeightDraft = { lexical: '1', structural: '1', semantic: '1' }

const NONNEGATIVE_DECIMAL_RE = /^(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?$/

const RRF_INVALID_NUMBER_ERROR = 'Each RRF weight must be a finite non-negative number.'
const RRF_ALL_ZERO_ERROR = 'At least one RRF weight must be greater than 0.'

type RRFWeightValidation =
  | { ok: true; weights: RRFWeights; invalidKeys: Record<RRFWeightKey, boolean>; error: '' }
  | { ok: false; weights: null; invalidKeys: Record<RRFWeightKey, boolean>; error: string }

export function rrfWeightsToDraft(weights?: RRFWeights): RRFWeightDraft {
  if (!weights) return DEFAULT_RRF_DRAFT
  return {
    lexical: String(weights.lexical),
    structural: String(weights.structural),
    semantic: String(weights.semantic),
  }
}

function parseRRFWeight(raw: string): number | null {
  const trimmed = raw.trim()
  if (!NONNEGATIVE_DECIMAL_RE.test(trimmed)) return null
  const value = Number(trimmed)
  return Number.isFinite(value) ? value : null
}

export function validateRRFWeights(draft: RRFWeightDraft): RRFWeightValidation {
  const lexical = parseRRFWeight(draft.lexical)
  const structural = parseRRFWeight(draft.structural)
  const semantic = parseRRFWeight(draft.semantic)
  const invalidKeys: Record<RRFWeightKey, boolean> = {
    lexical: lexical === null,
    structural: structural === null,
    semantic: semantic === null,
  }
  if (lexical === null || structural === null || semantic === null) {
    return { ok: false, weights: null, invalidKeys, error: RRF_INVALID_NUMBER_ERROR }
  }
  if (lexical === 0 && structural === 0 && semantic === 0) {
    return {
      ok: false,
      weights: null,
      invalidKeys: { lexical: true, structural: true, semantic: true },
      error: RRF_ALL_ZERO_ERROR,
    }
  }
  return {
    ok: true,
    weights: { lexical, structural, semantic },
    invalidKeys,
    error: '',
  }
}

export function isDefaultRRFWeights(draft: RRFWeightDraft): boolean {
  return draft.lexical === '1' && draft.structural === '1' && draft.semantic === '1'
}
