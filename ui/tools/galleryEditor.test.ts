import assert from 'node:assert/strict'
import test from 'node:test'

import type { GalleryState } from '../src/shared/contracts.ts'
import { canSaveGallery, createGalleryDraftEditor, createGalleryEditor } from '../src/shared/galleryEditor.ts'

function sampleGallery(): GalleryState {
  return {
    field: 'gallery',
    revision: '1',
    items: [
      { id: '10', revision: '1', label: 'front.png', mime: 'image/png', kind: 'image', position: 1, cover: true, previewUrl: '/g/10' },
      { id: '11', revision: '1', label: 'side.png', mime: 'image/png', kind: 'image', position: 2, cover: false, previewUrl: '/g/11' },
    ],
    upload: { mode: 'multipart', mediaTypes: ['image/png', 'image/jpeg'], maxBytes: 1024 * 1024 },
    minItems: 0,
    maxItems: 5,
    allowCover: true,
    canUpload: true,
    canSave: true,
    canDelete: true,
    loadUrl: '/admin/products/1/gallery/gallery',
    uploadUrl: '/admin/products/1/gallery/gallery/upload',
    saveUrl: '/admin/products/1/gallery/gallery',
  }
}

test('gallery editor handles multi-upload with single-file retry, reorder, cover, discard, and 409 conflict', async () => {
  let failSecondOnce = true
  let savedPayload: unknown
  let conflictOnce = true

  const editor = createGalleryEditor(sampleGallery(), {
    uploadFile: async (_url, file) => {
      if (file.name === 'bad-once.png' && failSecondOnce) {
        failSecondOnce = false
        throw new Error('Temporary network error')
      }
      return { receipt: `rcpt-${file.name}`, label: file.name, mime: file.type || 'image/png', kind: 'image', size: file.size }
    },
    saveGallery: async (_url, body) => {
      savedPayload = body
      if (conflictOnce) {
        conflictOnce = false
        return {
          status: 409,
          data: {
            current: { ...sampleGallery(), revision: '2' },
          },
        }
      }
      return {
        status: 200,
        data: {
          gallery: {
            ...sampleGallery(),
            revision: '3',
            items: [
              { id: '11', revision: '2', label: 'side.png', mime: 'image/png', kind: 'image', position: 1, cover: false, previewUrl: '/g/11' },
              { id: '12', revision: '1', label: 'good.png', mime: 'image/png', kind: 'image', position: 2, cover: true, previewUrl: '/g/12' },
            ],
          },
        },
      }
    },
    loadGallery: async () => ({ ...sampleGallery(), revision: '2' }),
  })

  // Multi-upload: first succeeds, second fails once, retry succeeds ONLY for failed file.
  editor.addFiles([
    new File(['aaa'], 'good.png', { type: 'image/png' }),
    new File(['bbb'], 'bad-once.png', { type: 'image/png' }),
  ])
  await new Promise(resolve => setTimeout(resolve, 15))
  assert.equal(editor.getState().items.length, 4)
  assert.equal(editor.getState().items[2].status, 'staged')
  assert.equal(editor.getState().items[3].status, 'failed')

  // Save is blocked while a failed upload exists.
  assert.equal(await editor.save(), false)

  // Retry only the failed upload.
  editor.retryUpload(editor.getState().items[3].uid)
  await new Promise(resolve => setTimeout(resolve, 15))
  assert.equal(editor.getState().items[3].status, 'staged')

  // Discard resets back to saved items without touching saved state!
  editor.discard()
  assert.equal(editor.getState().items.length, 2)
  assert.equal(editor.getState().dirty, false)

  // Reorder + cover + mark remove -> 409 preserves draft, reload refreshes revision, then save commits!
  editor.moveItem(1, 0)
  editor.setCover(editor.getState().items[0].uid)
  assert.equal(await editor.save(), false)
  assert.equal(editor.getState().write.phase, 'conflict')
  assert.equal(editor.getState().items[0].id, '11')

  await editor.reload()
  assert.equal(editor.getState().revision, '2')
  editor.moveItem(1, 0)
  assert.equal(await editor.save(), true)
  assert.equal(editor.getState().revision, '3')
  assert.ok(savedPayload)
  editor.dispose()
})

test('a gallery with no TUS client never falls back to multipart', async () => {
  const gallery = sampleGallery()
  gallery.upload!.mode = 'tus'
  const editor = createGalleryEditor(gallery)
  editor.addFiles([new File(['aaa'], 'photo.png', { type: 'image/png' })])
  await new Promise(resolve => setImmediate(resolve))
  const item = editor.getState().items.at(-1)!
  assert.equal(item.status, 'failed')
  assert.match(item.error!, /Resumable uploads are unavailable/)
})

test('gallery exit waits for all uploads, saves a complete draft once and never triggers the host reload', async () => {
  const gallery = sampleGallery()
  let writes = 0
  let refreshes = 0
  const editor = createGalleryDraftEditor(gallery, {
    uploadFile: async (_, file) => ({ receipt: 'receipt', label: file.name, mime: file.type, kind: 'image', size: file.size }),
    saveGallery: async (_, body) => {
      writes++
      assert.deepEqual(body, { revision: '1', removed: [], coverIndex: 2, items: [
        { id: '11', revision: '1' }, { id: '10', revision: '1' }, { uploadReceipt: 'receipt', label: 'new.png' },
      ] })
      const [front, side] = gallery.items
      return { status: 200, data: { gallery: { ...gallery, revision: '2', items: [
        { ...side, position: 1 }, { ...front, cover: false, position: 2 },
        { ...front, id: '12', label: 'new.png', position: 3 },
      ] } } }
    },
    onSaved: () => { refreshes++ },
  })
  editor.setCover('saved-11')
  assert.ok(editor.saveForLeave)
  editor.setCover('saved-10')
  assert.equal(editor.saveForLeave, undefined)
  editor.moveItem(1, 0)
  assert.ok(editor.saveForLeave)
  editor.toggleRemove('saved-11')
  assert.equal(editor.saveForLeave, undefined)
  assert.equal(canSaveGallery(editor.getState()), true)
  editor.toggleRemove('saved-11')
  editor.addFiles([new File(['png'], 'new.png', { type: 'image/png' })])
  assert.equal(editor.saveForLeave, undefined)
  await new Promise(resolve => setImmediate(resolve))
  editor.setCover(editor.getState().items[2].uid)
  const leave = editor.saveForLeave!
  const saved = leave()
  assert.equal(editor.saveForLeave, undefined)
  assert.equal(await saved, true)
  assert.equal(await leave(), false)
  assert.equal(writes, 1)
  assert.equal(refreshes, 0)
  assert.equal(editor.getState().dirty, false)
  assert.equal(editor.getState().coverUid, 'saved-12')
  editor.dispose()
})

test('a late gallery save or reload cannot overwrite a newer draft or resubmit a consumed receipt', async () => {
  const gallery = sampleGallery()
  const [front, side] = gallery.items
  const committed = { ...gallery, revision: '2', items: [
    { ...side, position: 1 }, { ...front, position: 2 }, { ...side, id: '12', position: 3, label: 'new.png' },
  ] }
  const editor = createGalleryDraftEditor(gallery, {
    uploadFile: async (_, file) => ({ receipt: 'receipt', label: file.name, mime: file.type, kind: 'image', size: file.size }),
    saveGallery: async () => ({ status: 200, data: { gallery: committed } }),
    loadGallery: async () => committed,
    onSaved: () => assert.fail('unexpected reload'),
  })
  editor.addFiles([new File(['png'], 'new.png', { type: 'image/png' })])
  await new Promise(resolve => setImmediate(resolve))
  editor.moveItem(1, 0)
  const pending = editor.saveForLeave?.()
  editor.setCover('saved-11')
  assert.equal(await pending, false)
  assert.equal(editor.getState().coverUid, 'saved-11')
  assert.equal(editor.getState().dirty, true)
  assert.equal(editor.getState().conflictCurrent, committed)
  assert.equal(editor.saveForLeave, undefined)
  assert.equal(await editor.save(), false)
  const reload = editor.reload()
  editor.moveItem(1, 0)
  await reload
  assert.equal(editor.getState().items[0].id, '10')
  editor.discard()
  assert.equal(editor.getState().revision, '2')
  assert.equal(editor.getState().items[0].id, '11')
  assert.equal(editor.getState().dirty, false)
  editor.dispose()
})

test('a failed upload or inconclusive gallery save never permits leaving or resending the write', async () => {
  const gallery = sampleGallery()
  for (const reply of [
    { status: 200, data: { gallery: { ...gallery, revision: '2', items: [] } } },
    { status: 200, data: { gallery: { ...gallery, revision: '2' } } }, // cover absent from reply
    { status: 409, data: { current: gallery } }, { status: 403 }, { status: 503 },
  ]) {
    let writes = 0
    const editor = createGalleryDraftEditor(gallery, {
      saveGallery: async () => { writes++; return reply },
    })
    editor.addFiles([new File(['unsupported'], 'file.txt', { type: 'text/plain' })])
    assert.equal(editor.saveForLeave, undefined)
    editor.discard()
    editor.setCover('saved-11')
    assert.equal(await editor.saveForLeave?.(), false)
    assert.equal(editor.getState().coverUid, 'saved-11')
    assert.equal(editor.getState().dirty, true)
    assert.equal(editor.saveForLeave, undefined)
    assert.equal(await editor.save(), false)
    assert.equal(writes, 1)
    editor.dispose()
  }
})
