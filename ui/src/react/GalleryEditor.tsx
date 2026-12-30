import { useContext, useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react'

import type { GalleryState } from '../shared/contracts.ts'
import { canSaveGallery, createGalleryDraftEditor, type GalleryEditorOptions } from '../shared/galleryEditor.ts'
import '../shared/galleryEditor.css'
import type { DraftScope } from '../shared/editorGuard.ts'
import { FormDraftGroup, useDraftGuard } from './hooks.ts'
import { Alert, Badge, Button } from './primitives.tsx'
import { useLocale } from './locale.ts'

export interface GalleryEditorProps {
  id: string
  label: string
  gallery: GalleryState
  disabled?: boolean
  options?: GalleryEditorOptions
  onSaved?: (gallery: GalleryState) => void
}

export function GalleryEditor({ id, label, gallery, disabled, options, onSaved }: GalleryEditorProps) {
  const { t } = useLocale()
  const fileInputRef = useRef<HTMLInputElement>(null)
  const validationRef = useRef<HTMLSpanElement>(null)
  const [dragIndex, setDragIndex] = useState<number | null>(null)
  const [dropActive, setDropActive] = useState(false)

  const draftGroup = useContext(FormDraftGroup)
  const controller = useMemo(
    () => createGalleryDraftEditor(gallery, {
      ...options,
      onSaved: next => {
        options?.onSaved?.(next)
        onSaved?.(next)
      },
    }, draftGroup),
    [gallery.field, gallery.saveUrl, draftGroup],
  )
  const state = useSyncExternalStore(controller.subscribe, controller.getState)
  const locked = disabled || state.write.busy
  const guard: DraftScope = {
    draftGroup,
    get save() { return disabled ? undefined : controller.saveForLeave },
    revision: controller.getState,
  }
  useDraftGuard(state.dirty || state.write.busy, guard)

  useEffect(() => {
    controller.syncProp(gallery)
  }, [controller, gallery])

  useEffect(() => () => controller.dispose(), [controller])
  useEffect(() => {
    if (state.write.validation) validationRef.current?.focus()
  }, [state.write.validation])

  const activeCount = state.items.filter(item => !item.removed).length
  const acceptAttr = state.upload?.mediaTypes?.join(',')

  return (
    <fieldset className="flint-gallery-editor" disabled={locked} data-gallery-editor={state.field} aria-label={label}>
      <div className="flint-gallery-toolbar">
        <div className="flint-gallery-actions">
          <Badge tone="neutral">{t('Items: {count}', { count: activeCount })}</Badge>
          {state.maxItems > 0 && <Badge tone="neutral">{`${activeCount} / ${state.maxItems}`}</Badge>}
        </div>
        {state.canSave && (
          <div className="flint-gallery-actions">
            {state.dirty && (
              <Button variant="secondary" disabled={state.write.busy} onClick={() => controller.discard()}>
                {t('Discard changes')}
              </Button>
            )}
            <Button
              disabled={!canSaveGallery(state)}
              onClick={() => void controller.save()}
              data-gallery-save={state.field}
            >
              {state.write.busy ? t('Saving...') : t('Save gallery')}
            </Button>
          </div>
        )}
      </div>

      {(state.write.phase === 'conflict' || state.conflictCurrent) && (
        <Alert tone="warning" title={t('This gallery changed since you opened it.')}>
          <p>{t('Reload the latest gallery before saving again.')}</p>
          <Button variant="secondary" onClick={() => void controller.reload()}>{t('Reload gallery')}</Button>
        </Alert>
      )}

      {state.write.message && state.write.phase !== 'conflict' && (
        <Alert tone="danger"><span ref={validationRef} tabIndex={-1}>{t(state.write.message)}</span></Alert>
      )}

      {state.canUpload && activeCount < state.maxItems && (
        <div
          className="flint-gallery-dropzone"
          data-drag-over={dropActive ? 'true' : undefined}
          onDragOver={event => {
            event.preventDefault()
            if (!locked) setDropActive(true)
          }}
          onDragLeave={() => setDropActive(false)}
          onDrop={event => {
            event.preventDefault()
            setDropActive(false)
            if (!locked && event.dataTransfer?.files?.length) {
              controller.addFiles(event.dataTransfer.files)
            }
          }}
        >
          <span>{t('Drop files here or choose files to upload.')}</span>
          <input
            ref={fileInputRef}
            id={id}
            type="file"
            multiple
            accept={acceptAttr}
            hidden
            onChange={event => {
              if (!locked && event.currentTarget.files?.length) {
                controller.addFiles(event.currentTarget.files)
                event.currentTarget.value = ''
              }
            }}
          />
          <Button variant="secondary" onClick={() => fileInputRef.current?.click()} data-gallery-add={state.field}>
            {t('Add files')}
          </Button>
        </div>
      )}

      {state.items.length === 0 ? (
        <p className="flint-gallery-empty">{t('No gallery items yet.')}</p>
      ) : (
        <ol className="flint-gallery-grid" data-gallery-list={state.field}>
          {state.items.map((item, index) => {
            const isCover = state.allowCover && !item.removed && state.coverUid === item.uid
            return (
              <li
                key={item.uid}
                className="flint-gallery-card"
                data-gallery-item={item.id ?? item.uid}
                data-status={item.status}
                data-cover={isCover ? 'true' : undefined}
                data-removed={item.removed ? 'true' : undefined}
                draggable={!locked && state.canSave && !item.removed}
                onDragStart={() => setDragIndex(locked ? null : index)}
                onDragOver={event => {
                  if (!locked && dragIndex !== null && state.canSave) event.preventDefault()
                }}
                onDrop={event => {
                  event.preventDefault()
                  if (!locked && dragIndex !== null) {
                    controller.moveItem(dragIndex, index)
                    setDragIndex(null)
                  }
                }}
                onDragEnd={() => setDragIndex(null)}
              >
                <div className="flint-gallery-media">
                  {item.kind === 'image' && item.previewUrl ? (
                    <img src={item.previewUrl} alt={item.label} />
                  ) : item.kind === 'video' && item.previewUrl ? (
                    <video src={item.previewUrl} controls preload="metadata" />
                  ) : (
                    <span>{item.label}</span>
                  )}
                </div>

                <div className="flint-gallery-meta">
                  <span className="flint-gallery-name" title={item.label}>{item.label}</span>
                  <div className="flint-gallery-badges">
                    {isCover && <Badge tone="info">{t('Cover')}</Badge>}
                    {item.status === 'uploading' && <Badge tone="warning">{t('Uploading...')}</Badge>}
                    {item.status === 'staged' && <Badge tone="warning">{t('Uploaded, unsaved')}</Badge>}
                    {item.status === 'failed' && <Badge tone="danger">{t('Upload failed')}</Badge>}
                    {item.removed && <Badge tone="danger">{t('Marked for removal')}</Badge>}
                  </div>
                  {item.error && <p className="flint-field-error" role="alert">{t(item.error)}</p>}
                </div>

                {state.canSave && (
                  <div className="flint-gallery-controls">
                    {item.status === 'failed' && (
                      <Button variant="secondary" onClick={() => controller.retryUpload(item.uid)} data-gallery-retry={item.uid}>
                        {t('Retry')}
                      </Button>
                    )}
                    {!item.removed && (
                      <>
                        <Button
                          variant="secondary"
                          disabled={index === 0}
                          aria-label={t('Move {name} earlier', { name: item.label })}
                          onClick={() => controller.moveItem(index, index - 1)}
                          data-gallery-earlier={item.id ?? item.uid}
                        >
                          ←
                        </Button>
                        <Button
                          variant="secondary"
                          disabled={index === state.items.length - 1}
                          aria-label={t('Move {name} later', { name: item.label })}
                          onClick={() => controller.moveItem(index, index + 1)}
                          data-gallery-later={item.id ?? item.uid}
                        >
                          →
                        </Button>
                        {state.allowCover && !isCover && item.status !== 'failed' && (
                          <Button
                            variant="secondary"
                            onClick={() => controller.setCover(item.uid)}
                            data-gallery-cover={item.id ?? item.uid}
                          >
                            {t('Set as cover')}
                          </Button>
                        )}
                      </>
                    )}
                    {(item.status !== 'saved' || state.canDelete) && (
                      <Button
                        variant={item.removed ? 'secondary' : 'danger'}
                        onClick={() => controller.toggleRemove(item.uid)}
                        data-gallery-remove={item.id ?? item.uid}
                      >
                        {item.removed ? t('Undo remove') : t('Remove')}
                      </Button>
                    )}
                  </div>
                )}
              </li>
            )
          })}
        </ol>
      )}

      <p className="flint-sr-only" role="status" aria-live="polite">{state.announcement}</p>
    </fieldset>
  )
}
