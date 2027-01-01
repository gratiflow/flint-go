import assert from 'node:assert/strict'
import test from 'node:test'

import type { Field, FormProps, SectionForm } from '../src/shared/contracts.ts'
import { createEditor } from '../src/shared/editor.ts'
import { inlineSummary } from '../src/shared/inlineSection.ts'
import { starCount } from '../src/shared/rating.ts'
import { createSectionEditorState, resolveSectionConflict, sectionDraft, type SectionRequest } from '../src/shared/sectionEditor.ts'
import { sectionView } from '../src/shared/sectionFields.ts'

const field = (key: string, kind = 'integer'): Field => ({
  key, kind, label: key, update: true, create: false, read: true,
  required: true, nullable: false, filter: false,
})

function car(): SectionForm {
  return {
    key: 'car', title: 'Car', titles: { ru: 'Автомобиль' }, inline: true,
    fields: ['make', 'model', 'year'].map(key => field(key)), targetKey: '1',
    saveUrl: '/office/clients/1/sections/car', searchUrl: '/office/clients/1/sections/car/choices',
    values: { make: '11', model: '17', year: '2013' }, snapshot: 'car-v1',
    relations: { make: [], model: ['make'] },
    relationChoices: { make: [{ value: '11', label: 'Hyundai' }], model: [{ value: '17', label: 'Santa Fe' }] },
  }
}

test('a standalone group invalidates stale models and never displays raw relation IDs', t => {
  const editor = createSectionEditorState(car())
  t.after(editor.subscribe(() => {}))
  const view = () => sectionView(editor.getState(), 'ru')
  const summary = () => inlineSummary(view().inline!, 'ru')
  assert.equal(view().inline?.title, 'Автомобиль')
  assert.equal(summary().text, 'Hyundai Santa Fe 2013')
  const source = view().automatic![1].searchUrl
  assert.equal(typeof source, 'function')
  editor.setValue('year', '2022')
  assert.equal(view().automatic![1].searchUrl, source)
  editor.setValue('make', '15')
  assert.deepEqual(editor.getState().values, { make: '15', model: null, year: '2022' })
  assert.notEqual(view().automatic![1].searchUrl, source)
  assert.deepEqual(view().automatic![1].choices, [])
  assert.equal(summary().text, 'Hyundai Santa Fe 2013')
  const updated = car()
  updated.relationChoices = {}
  editor.sync(updated)
  assert.equal(summary().text, '2013')
})

test('resetting the model cannot restore a choice from a different make', async t => {
  const save = t.mock.fn(async (_request: SectionRequest) => ({
    status: 422, data: { errors: { model: 'Required' } },
  }))
  const editor = createSectionEditorState(car(), { save })
  editor.setValue('make', '15')
  assert.equal(editor.getState().values.model, null)
  editor.setValue('model', '99')
  assert.equal(editor.getState().values.model, '99')
  editor.resetField('model')
  assert.equal(editor.getState().values.model, null)
  assert.deepEqual(editor.getState().changedFields, ['make', 'model'])

  await editor.save()
  assert.equal(save.mock.callCount(), 1)
  const [request] = save.mock.calls[0].arguments
  assert.deepEqual(request.values, { make: '15', model: null, year: '2013' })
  assert.deepEqual(request.changes, { make: '15', model: null })
  editor.resetField('make')
  assert.deepEqual(editor.getState().values, car().values)
  assert.deepEqual(editor.getState().changedFields, [])
  assert.equal(editor.getState().dirty, false)
})

test('cancelling one inline edit restores only its own values and invalidated choices', () => {
  const card = car()
  const name = { key: 'name', values: { name: 'Alex' }, saveUrl: '/office/clients/1/sections/name', snapshot: 'n1' }
  const props = {
    mode: 'edit', record: { id: '1', revision: '1', values: { ...card.values, ...name.values } },
    resource: { key: 'clients', title: 'Clients', url: '/office/clients', canCreate: false, fields: [field('name', 'text'), ...card.fields] },
    submitUrl: '/office/clients/1', sectionState: { revision: '1', remainderSnapshot: 'other', sections: { car: card, name } },
  } as FormProps
  const editor = createEditor(props, () => {})
  editor.set('name', 'My draft')
  editor.set('make', '22')
  assert.equal(editor.getState().values.model, null)
  editor.cancelSection('car')
  assert.deepEqual(editor.getState().changed, { name: 'My draft' })
  assert.equal(editor.getState().values.model, '17')
  editor.set('year', '2022')
  editor.cancelSection('name')
  assert.deepEqual(editor.getState().changed, { year: '2022' })
})

test('the rating uses server lock metadata and distinguishes an unrated item', () => {
  const form: SectionForm = {
    key: 'rating', targetKey: '8', title: 'Rating', inline: true, snapshot: 'r1', saveUrl: '/office/ratings/8',
    fields: [{ ...field('quality'), rating: { stars: 7, once: true, confirm: true } }], values: { quality: '0' },
  }
  const editor = createSectionEditorState(form)
  const stars = () => inlineSummary(sectionView(editor.getState(), 'en').inline!, 'en').rating!
  assert.equal(stars().disabled, false)
  editor.sync({ ...form, values: { quality: '4' }, lockedRatings: { quality: true } })
  assert.equal(stars().value, '4')
  assert.equal(stars().disabled, true)
  assert.equal(starCount(stars().stars), 7)
  assert.equal(starCount(), 5)
})

test('keeping a draft never restores a rating another user has locked', () => {
  const base = { key: 'review', values: { quality: '0', note: '' }, saveUrl: '/office/review', snapshot: 'v1' }
  const current = { ...base, snapshot: 'v2', values: { quality: '4', note: '' }, lockedRatings: { quality: true } }
  const draft = sectionDraft({ sections: { review: base }, remainderSnapshot: 'rest' })
  draft.conflicts.set('review', current)
  const initial = { ...base.values }
  const mine = { quality: '1', note: 'My note' }
  resolveSectionConflict(draft, current, true, initial, mine)
  assert.deepEqual(initial, current.values)
  assert.deepEqual(mine, { note: 'My note' })
})

test('an inline conflict displays all three ratings but keeps only the unlocked note', async () => {
  const review: SectionForm = {
    key: 'review', inline: true, targetKey: '8', saveUrl: '/office/review', snapshot: 'v1',
    fields: [field('quality'), field('note', 'text')], values: { quality: '0', note: '' },
  }
  const current = { ...review, snapshot: 'v2', values: { quality: '4', note: 'Remote' }, lockedRatings: { quality: true } }
  const editor = createSectionEditorState(review, {
    save: async () => ({ status: 409, data: { sectionState: { sections: { review: current }, remainderSnapshot: 'rest' } } }),
  })
  editor.setValue('quality', '1')
  editor.setValue('note', 'My note')
  await editor.save()
  const view = sectionView(editor.getState(), 'en')
  assert.equal(view.inline?.conflict, true)
  assert.equal(view.automatic?.[0].disabled, true)
  assert.deepEqual(view.conflict, [
    { key: 'quality', label: 'quality', original: '0', current: '4', mine: '1', locked: true },
    { key: 'note', label: 'note', original: '""', current: 'Remote', mine: 'My note' },
  ])
  editor.resolveConflict(true)
  assert.deepEqual(editor.getState().values, { quality: '4', note: 'My note' })
  assert.deepEqual(editor.getState().changedFields, ['note'])
})

test('a clean inline section stays locked after a committed save until the failed read succeeds', async t => {
  const section = car()
  const values = { ...section.values, year: '2022' }
  const save = t.mock.fn(async () => ({ status: 200, data: { version: 'v2', values } }))
  let reads = 0
  const editor = createSectionEditorState(section, {
    save, reloadAfterSave: true,
    load: async () => ++reads === 1 ? { status: 503 } : { status: 200, data: { version: 'v3', values } },
  })
  const view = () => sectionView(editor.getState(), 'en').inline
  editor.setValue('year', '2022')
  await editor.save()
  assert.partialDeepStrictEqual(view(), { dirty: false, stopped: true, failed: true, busy: false })
  assert.equal(editor.getState().canReload, true)
  await editor.load()
  assert.partialDeepStrictEqual(view(), { dirty: false, stopped: false, failed: false, busy: false })
  assert.equal(editor.getState().section.snapshot, 'v3')
  assert.equal(reads, 2)
  assert.equal(save.mock.callCount(), 1)
})
