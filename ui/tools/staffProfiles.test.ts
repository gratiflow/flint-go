import assert from 'node:assert/strict'
import test from 'node:test'

import {
  createStaffProfileEditor, requestStaffClose, staffEditorIdentity, syncStaffAccess, type StaffRequestFn,
} from '../src/shared/staffProfiles.ts'

async function editedStaffProfile(reply: object) {
  const editor = createStaffProfileEditor('/staff', {
    notifyOnOutcome: false,
    request: async <T>(_url: string, options?: { method?: string }) => ({
      response: { status: 200, ok: true },
      data: (options?.method === 'PATCH' ? reply : {
        record: { id: '1', name: 'Employee', version: '1', values: { extension: '120' } },
        readable: ['extension'], editable: ['extension'], saveUrl: '/staff/1',
      }) as T,
    }),
  })
  await editor.openProfile('1')
  editor.setField('extension', '210')
  return editor
}

test('staff reloads preserve equivalent editors and reset on changes to the target or its grants', async () => {
  const props = { listUrl: '/staff', fields: [{ key: 'extension', label: 'Ext' }], writable: true }
  const identity = staffEditorIdentity(props)
  assert.equal(staffEditorIdentity(structuredClone(props)), identity)
  assert.notEqual(staffEditorIdentity({ ...props, writable: false }), identity)
  assert.notEqual(staffEditorIdentity({ ...props, fields: [] }), identity)
  assert.notEqual(staffEditorIdentity({ ...props, listUrl: '/other' }), identity)

  const item = { id: '1', name: 'Employee', editable: true }
  const page = { items: [item], page: 1, total: 1, pageSize: 1 }
  const editor = await editedStaffProfile({})
  syncStaffAccess(editor, page, { ...page, items: [{ ...item, name: 'Updated' }] })
  assert.equal(editor.getState().draft.extension, '210')
  const shifted = { ...page, items: [{ ...item, id: '2' }], total: 2 }
  syncStaffAccess(editor, page, shifted)
  syncStaffAccess(editor, shifted, page)
  assert.equal(editor.getState().draft.extension, '210')
  assert.equal(editor.getState().record?.version, '1')
  syncStaffAccess(editor, page, { ...page, items: [{ ...item, editable: false }] })
  assert.equal(editor.getState().open, false)
  assert.deepEqual(editor.getState().draft, {})
  editor.dispose()
})

test('a partial staff projection cannot confirm a write or replace the draft', async () => {
  const editor = await editedStaffProfile({
    changed: true, record: { id: '1', name: 'Employee', version: '2', values: {} },
    readable: ['extension'], editable: ['extension'], saveUrl: '/staff/1',
  })
  assert.equal(await editor.saveForLeave(), false)
  assert.equal(editor.getState().write.phase, 'unknown')
  assert.equal(editor.getState().draft.extension, '210')
  assert.equal(editor.getState().record?.version, '1')
  assert.equal(editor.getState().canSave, false)
  editor.dispose()
})

test('null staff grants revoke editing and reading without inheriting the previous permissions', async () => {
  for (const readable of [['extension'], null]) {
    const editor = await editedStaffProfile({
      changed: true, record: { id: '1', name: 'Employee', version: '2', values: readable ? { extension: '210' } : {} },
      readable, editable: null,
    })
    assert.equal(await editor.saveForLeave(), !!readable)
    editor.setField('extension', '300')
    assert.deepEqual(editor.getState().draft, {})
    assert.deepEqual(editor.getState().editable, [])
    assert.deepEqual(editor.getState().readable, readable ?? [])
    assert.equal(editor.getState().record?.values.extension, readable ? '210' : undefined)
    assert.equal(editor.getState().saveUrl, '')
    assert.equal(editor.getState().canSave, false)
    editor.dispose()
  }
})

test('a narrower profile drops revoked values and accepts explicit nulls in the remaining projection', async () => {
  const editor = await editedStaffProfile({
    changed: true, record: { id: '1', name: 'Employee', version: '2', values: { notes: null, extension: '210' } },
    readable: ['notes'], editable: ['notes'], saveUrl: '/staff/1',
  })
  assert.equal(await editor.saveForLeave(), true)
  editor.setField('extension', '300')
  assert.deepEqual(editor.getState().draft, { notes: '' })
  assert.deepEqual(editor.getState().record?.values, { notes: null })
  assert.equal(editor.getState().hasChanges, false)
  editor.dispose()
})

test('closing a staff drawer guards unsaved edits and ignores outdated confirmations', async () => {
  const editor = createStaffProfileEditor('/staff', {
    request: async <T>() => ({
      response: { status: 200, ok: true },
      data: {
        record: { id: '1', name: 'A', version: '1', values: { extension: '105' } },
        readable: ['extension'], editable: ['extension'], saveUrl: '/staff/1',
      } as T,
    }),
  })
  await editor.openProfile('1')
  editor.setField('extension', '110')
  await requestStaffClose(editor, async () => false)
  assert.equal(editor.getState().draft.extension, '110')
  await requestStaffClose(editor, async () => {
    editor.setField('extension', '120')
    return true
  })
  assert.equal(editor.getState().draft.extension, '120')
  await requestStaffClose(editor, async () => true)
  assert.equal(editor.getState().open, false)
  editor.dispose()
})

test('staff profile editor handles load, CAS save, 422 validation, 409 conflict, and 403 revocation', async () => {
  let mode: 'ok' | '422' | '409' | '403' = '422'
  let savedCalls = 0
  let accessChanged = 0

  const request: StaffRequestFn = async <T>(_url: string, opts?: { method?: string }) => {
    if (opts?.method === 'GET') {
      return {
        response: { status: 200, ok: true },
        data: {
          record: { id: 'emp-a', version: '1', name: 'Alice', subtitle: 'Engineering', values: { job_title: 'Engineer', extension: '101' } },
          readable: ['job_title', 'extension'],
          editable: ['job_title', 'extension'],
          saveUrl: '/admin/staff/emp-a',
        } as T,
      }
    }
    if (mode === '422') {
      return { response: { status: 422, ok: false }, data: { errors: { extension: 'Too long' }, message: 'Check the submitted fields.' } as T }
    }
    if (mode === '409') {
      return {
        response: { status: 409, ok: false },
        data: {
          code: 'record_changed',
          readable: ['job_title', 'extension'], editable: ['job_title', 'extension'], saveUrl: '/admin/staff/emp-a',
          current: { id: 'emp-a', version: '2', name: 'Alice', values: { job_title: 'Staff Engineer', extension: '101' } },
        } as T,
      }
    }
    if (mode === '403') {
      return { response: { status: 403, ok: false }, data: { message: 'Access denied.' } as T }
    }
    return {
      response: { status: 200, ok: true },
      data: {
        changed: true,
        record: { id: 'emp-a', version: '3', name: 'Alice', values: { job_title: 'Principal', extension: '101' } },
        readable: ['job_title', 'extension'],
        editable: ['job_title', 'extension'],
        saveUrl: '/admin/staff/emp-a',
      } as T,
    }
  }

  const editor = createStaffProfileEditor('/admin/staff', {
    request,
    notifyOnOutcome: false,
    onSaved: () => { savedCalls++ },
    onAccessChanged: () => { accessChanged++ },
  })

  assert.equal(await editor.openProfile('emp-a'), true)
  assert.equal(editor.getState().record?.version, '1')
  assert.equal(editor.getState().hasChanges, false)

  // 422 validation
  editor.setField('extension', '999999999999')
  assert.equal(editor.getState().hasChanges, true)
  assert.equal(await editor.save(), false)
  assert.equal(editor.getState().write.errors.extension, 'Too long')

  // 409 conflict + keep draft adopts version 2
  editor.setField('extension', '101')
  editor.setField('job_title', 'Principal')
  mode = '409'
  assert.equal(await editor.save(), false)
  assert.equal(editor.getState().write.conflict?.version, '2')
  editor.resolveConflict(true)
  assert.equal(editor.getState().record?.version, '2')
  assert.equal(editor.getState().draft.job_title, 'Principal')

  // Valid CAS save
  mode = 'ok'
  assert.equal(await editor.save(), true)
  assert.equal(savedCalls, 1)
  assert.equal(editor.getState().record?.version, '3')
  assert.equal(editor.getState().hasChanges, false)

  // Revocation (403) closes drawer and refreshes directory
  editor.setField('job_title', 'Director')
  mode = '403'
  assert.equal(await editor.save(), false)
  assert.equal(editor.getState().open, false)
  assert.equal(accessChanged, 1)
  editor.dispose()
})

test('a drawer save on leave refreshes only on local close and clears a profile that left scope', async () => {
  let reloads = 0
  let revoked = 0
  const editor = createStaffProfileEditor('/staff', {
    notifyOnOutcome: false,
    onSaved: () => { reloads++ },
    onAccessChanged: () => { revoked++ },
    request: async <T>(url: string, options?: { method?: string }) => {
      const saving = options?.method === 'PATCH'
      return { response: { status: 200, ok: true }, data: (saving && url === '/staff/2' ? { changed: true } : {
        record: { id: url.split('/').at(-1), name: 'Employee', version: saving ? '2' : '1', values: { extension: saving ? '210' : '120' } },
        changed: true, readable: ['extension'], editable: ['extension'], saveUrl: url,
      }) as T }
    },
  })
  await editor.openProfile('1')
  editor.setField('extension', '210')
  await requestStaffClose(editor, editor.saveForLeave, () => { reloads++ })
  assert.equal(editor.getState().open, false)
  assert.equal(reloads, 1)
  await editor.openProfile('1')
  editor.setField('extension', '210')
  assert.equal(await editor.saveForLeave(), true)
  assert.equal(editor.getState().hasChanges, false)
  assert.equal(reloads, 1)
  await editor.openProfile('2')
  editor.setField('extension', '210')
  assert.equal(await editor.saveForLeave(), false)
  assert.equal(revoked, 1)
  assert.equal(editor.getState().record, null)
  assert.equal(editor.getState().saveUrl, '')
  assert.deepEqual(editor.getState().draft, {})
  editor.dispose()
})

test('staff conflict rebases only edited, still authorized fields and uses fresh grants and URL', async () => {
  const submitted: unknown[] = []
  const editor = createStaffProfileEditor('/staff', {
    notifyOnOutcome: false,
    request: async <T>(url: string, options?: { method?: string; body?: unknown }) => {
      if (options?.method === 'GET') return {
        response: { status: 200, ok: true },
        data: {
          record: { id: '1', name: 'Employee', version: '1', values: { job: 'A', ext: '120', room: 'B', notes: 'old' } },
          readable: ['job', 'ext', 'room', 'notes'], editable: ['job', 'ext', 'room', 'notes'], saveUrl: '/staff/1',
        } as T,
      }
      submitted.push({ url, body: options?.body })
      return {
        response: { status: 409, ok: false },
        data: {
          current: { id: '1', name: 'Employee', version: '2', values: { job: 'D', room: 'E', notes: 'readonly', ext: 'hidden' } },
          readable: ['job', 'room', 'notes'], editable: ['job', 'room'], saveUrl: '/staff/1/new',
        } as T,
      }
    },
  })
  await editor.openProfile('1')
  editor.setField('job', 'C')
  editor.setField('ext', '220')
  editor.setField('notes', 'draft')
  assert.equal(await editor.saveForLeave(), false)
  assert.deepEqual(editor.getState().record?.values, { job: 'D', room: 'E', notes: 'readonly' })
  assert.deepEqual(editor.getState().write.conflict?.values, editor.getState().record?.values)
  assert.deepEqual(editor.getState().draft, { job: 'C', room: 'E' })
  assert.equal(await editor.save(), false)
  editor.resolveConflict(true)
  editor.setField('notes', 'denied')
  editor.setField('ext', 'denied')
  assert.equal(await editor.save(), false)
  assert.equal(submitted.length, 2)
  assert.deepEqual(submitted[1], { url: '/staff/1/new', body: { expectedVersion: '2', values: { job: 'C' } } })
  editor.resolveConflict(false)
  assert.deepEqual(editor.getState().draft, { job: 'D', room: 'E' })
  assert.equal(editor.getState().hasChanges, false)
  editor.dispose()
})

test('incomplete staff conflicts require a fresh read, retain changes through failure and clear on denial', async () => {
  for (const legacy of [true, false]) {
    let reads = 0
    let writes = 0
    let revoked = 0
    const editor = createStaffProfileEditor('/staff', {
      notifyOnOutcome: false,
      onAccessChanged: () => { revoked++ },
      request: async <T>(_url: string, options?: { method?: string }) => {
        if (options?.method === 'PATCH') {
          writes++
          return { response: { status: 409, ok: false }, data: (legacy ? {
            current: { id: '1', name: 'Employee', version: '2', values: { job: 'B' } },
          } : {}) as T }
        }
        reads++
        if (reads === 2 || reads === 4) return { response: { status: reads === 2 ? 503 : 403, ok: false } }
        return {
          response: { status: 200, ok: true },
          data: {
            record: { id: '1', name: 'Employee', version: String(reads), values: { job: 'A', ext: '120' } },
            readable: ['job', 'ext'], editable: ['job', 'ext'], saveUrl: '/staff/1',
          } as T,
        }
      },
    })
    await editor.openProfile('1')
    editor.setField('job', 'C')
    editor.setField('ext', '220')
    assert.equal(await editor.save(), false)
    assert.equal(editor.getState().record, null)
    assert.deepEqual(editor.getState().draft, {})
    await editor.resolveConflict(true)
    assert.equal(editor.getState().write.phase, 'conflict')
    assert.equal(editor.getState().hasChanges, true)
    assert.equal(await editor.save(), false)
    assert.equal(writes, 1)
    await editor.resolveConflict(true)
    assert.deepEqual(editor.getState().draft, { job: 'C', ext: legacy ? '120' : '220' })
    assert.equal(editor.getState().record?.version, '3')
    assert.equal(writes, 1)
    assert.equal(await editor.save(), false)
    await editor.resolveConflict(true)
    assert.equal(editor.getState().open, false)
    assert.equal(editor.getState().hasChanges, false)
    assert.equal(revoked, 1)
    editor.dispose()
  }
})
