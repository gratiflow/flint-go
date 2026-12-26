import type { Field, Values } from './contracts.ts'

const zeroDecimalCurrencies = new Set([
  'BIF', 'CLP', 'DJF', 'GNF', 'ISK', 'JPY', 'KMF', 'KRW',
  'PYG', 'RWF', 'UGX', 'UYI', 'VND', 'VUV', 'XAF', 'XOF', 'XPF',
])

const threeDecimalCurrencies = new Set([
  'BHD', 'IQD', 'JOD', 'KWD', 'LYD', 'OMR', 'TND',
])

export function currencyDecimals(code?: string): number {
  const upper = code?.trim().toUpperCase() ?? ''
  if (!upper) return 2
  if (zeroDecimalCurrencies.has(upper)) return 0
  if (threeDecimalCurrencies.has(upper)) return 3
  return 2
}

export function resolveFieldCurrency(field: Pick<Field, 'currency' | 'currencyColumn'>, record?: Values): string | undefined {
  if (field.currencyColumn && record) {
    const raw = record[field.currencyColumn]
    if (typeof raw === 'string' && /^[A-Za-z]{3}$/.test(raw.trim())) {
      return raw.trim().toUpperCase()
    }
  }
  return field.currency || undefined
}

/** Format an exact integer minor-unit value as a decimal input string without floating point. */
export function formatMinorDecimal(value: unknown, decimals: number): string {
  if (value === null || value === undefined || value === '') return ''
  const text = String(value).trim()
  if (!/^-?\d+$/.test(text)) return text
  if (decimals <= 0) return text
  const neg = text.startsWith('-')
  const digits = neg ? text.slice(1) : text
  const padded = digits.padStart(decimals + 1, '0')
  const whole = padded.slice(0, -decimals)
  const frac = padded.slice(-decimals)
  return `${neg ? '-' : ''}${whole}.${frac}`
}

/** Parse a user-entered decimal string into an exact integer string of minor units (no floats). */
export function parseDecimalToMinor(raw: string, decimals: number): string | null {
  const trimmed = raw.trim().replace(',', '.')
  if (trimmed === '') return ''
  const match = /^([+-]?)(\d*)(?:\.(\d*))?$/.exec(trimmed)
  if (!match) return null
  const [, sign, wholeRaw, fracRaw = ''] = match
  if (!wholeRaw && !fracRaw) return null
  if (fracRaw.length > decimals) return null
  const whole = wholeRaw || '0'
  const frac = fracRaw.padEnd(decimals, '0')
  const combined = (whole + frac).replace(/^0+(?=\d)/, '') || '0'
  return sign === '-' && combined !== '0' ? `-${combined}` : combined
}

export function formatBytes(value: unknown): string {
  const text = String(value ?? '').trim()
  if (!/^-?\d+$/.test(text)) return text || '—'
  let bytes = Number(text)
  if (!Number.isFinite(bytes)) return text
  const neg = bytes < 0
  bytes = Math.abs(bytes)
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let idx = 0
  while (bytes >= 1024 && idx < units.length - 1) {
    bytes /= 1024
    idx++
  }
  const formatted = idx === 0 ? String(bytes) : bytes.toFixed(bytes >= 10 ? 1 : 2).replace(/\.0+$/, '')
  return `${neg ? '-' : ''}${formatted} ${units[idx]}`
}

export function formatDurationMs(value: unknown): string {
  const text = String(value ?? '').trim()
  if (!/^-?\d+$/.test(text)) return text || '—'
  const ms = Number(text)
  if (!Number.isFinite(ms)) return text
  const abs = Math.abs(ms)
  const sign = ms < 0 ? '-' : ''
  if (abs < 1000) return `${sign}${abs} ms`
  if (abs < 60_000) return `${sign}${(abs / 1000).toFixed(2).replace(/\.?0+$/, '')} s`
  if (abs < 3_600_000) {
    const mins = Math.floor(abs / 60_000)
    const secs = Math.round((abs % 60_000) / 1000)
    return secs > 0 ? `${sign}${mins}m ${secs}s` : `${sign}${mins}m`
  }
  const hours = Math.floor(abs / 3_600_000)
  const mins = Math.round((abs % 3_600_000) / 60_000)
  return mins > 0 ? `${sign}${hours}h ${mins}m` : `${sign}${hours}h`
}
