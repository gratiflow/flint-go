import { useEffect, useState } from 'react'
import { appendRetryNonce, resolveMediaKind, type MediaPreviewProps } from '../shared/mediaPreview.ts'
import { useLocale } from './locale.ts'
import '../shared/mediaPreview.css'

export function MediaPreview({
  src,
  mime,
  kind,
  alt = '',
  poster,
  downloadable = false,
  downloadUrl,
  openUrl,
  onRefreshSrc,
}: MediaPreviewProps) {
  const { t } = useLocale()
  const [activeSrc, setActiveSrc] = useState(src)
  const [attempt, setAttempt] = useState(0)
  const [failed, setFailed] = useState(false)
  const [retrying, setRetrying] = useState(false)

  useEffect(() => {
    setActiveSrc(src)
    setAttempt(0)
    setFailed(false)
  }, [src])

  const resolvedKind = resolveMediaKind({ kind, mime, src: activeSrc })
  const effectiveSrc = attempt > 0 ? appendRetryNonce(activeSrc, attempt) : activeSrc

  async function retry() {
    setRetrying(true)
    setFailed(false)
    try {
      if (onRefreshSrc) {
        const refreshed = await onRefreshSrc()
        if (refreshed) {
          setActiveSrc(refreshed)
          setAttempt(0)
          return
        }
      }
      setAttempt(n => n + 1)
    } catch {
      setFailed(true)
    } finally {
      setRetrying(false)
    }
  }

  return (
    <div className="flint-media-preview" data-media-kind={resolvedKind}>
      {failed ? (
        <div className="flint-media-preview-error" role="alert">
          <span>{t('Could not load media preview.')}</span>
          <button type="button" className="flint-button flint-button-secondary" disabled={retrying} onClick={() => void retry()}>
            {t('Retry')}
          </button>
        </div>
      ) : resolvedKind === 'video' ? (
        <video key={effectiveSrc} src={effectiveSrc} poster={poster} controls playsInline preload="metadata"
          aria-label={alt || undefined} onError={() => setFailed(true)} />
      ) : resolvedKind === 'audio' ? (
        <audio key={effectiveSrc} src={effectiveSrc} controls preload="metadata"
          aria-label={alt || undefined} onError={() => setFailed(true)} />
      ) : resolvedKind === 'image' ? (
        <img key={effectiveSrc} src={effectiveSrc} alt={alt} loading="lazy" onError={() => setFailed(true)} />
      ) : resolvedKind === 'pdf' ? (
        <iframe key={effectiveSrc} className="flint-media-preview-pdf" src={effectiveSrc}
          title={alt || t('PDF preview')} onError={() => setFailed(true)} />
      ) : null}
      {(openUrl || downloadable) && (
        <div className="flint-media-preview-links">
          {openUrl && <a href={openUrl} target="_blank" rel="noopener">{t('Open file')}</a>}
          {downloadable && <a href={downloadUrl || activeSrc} download>{t('Download')}</a>}
        </div>
      )}
    </div>
  )
}
