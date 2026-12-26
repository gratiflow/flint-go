export type MediaPreviewKind = 'image' | 'audio' | 'video' | 'pdf' | 'unknown'

export interface MediaPreviewProps {
  src: string
  mime?: string
  kind?: MediaPreviewKind
  alt?: string
  poster?: string
  downloadable?: boolean
  downloadUrl?: string
  openUrl?: string
  onRefreshSrc?: () => Promise<string>
}

export function resolveMediaKind(input: { kind?: MediaPreviewKind; mime?: string; src?: string }): MediaPreviewKind {
  if (input.kind && input.kind !== 'unknown') return input.kind
  const mime = (input.mime ?? '').trim().toLowerCase()
  if (mime.startsWith('image/') && mime !== 'image/svg+xml') return 'image'
  if (mime.startsWith('audio/')) return 'audio'
  if (mime.startsWith('video/')) return 'video'
  if (mime === 'application/pdf') return 'pdf'
  const path = (input.src ?? '').split(/[?#]/, 1)[0]?.toLowerCase() ?? ''
  if (/\.(?:png|jpe?g|webp|gif|avif)$/.test(path)) return 'image'
  if (/\.(?:mp3|wav|ogg|m4a|flac|aac|opus|weba)$/.test(path) && mime === '') return 'audio'
  if (/\.(?:mp4|mov|m4v|ogv|webm)$/.test(path)) return 'video'
  if (/\.pdf$/.test(path)) return 'pdf'
  return 'unknown'
}

export function appendRetryNonce(src: string, attempt: number): string {
  if (!src || attempt <= 0) return src
  const sep = src.includes('?') ? '&' : '?'
  return `${src}${sep}_retry=${attempt}`
}
