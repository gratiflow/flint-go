import assert from 'node:assert/strict'
import { describe, it } from 'node:test'

import { effectiveCapabilities, type AccessData } from '../src/shared/access.ts'
import { permissionTemplates } from '../src/shared/accessPermissions.ts'
import { display } from '../src/shared/gridValue.ts'
import { currencyDecimals, formatBytes, formatDurationMs, formatMinorDecimal, parseDecimalToMinor, resolveFieldCurrency } from '../src/shared/money.ts'
import { collectionActionControl } from '../src/shared/recordActions.ts'

const id = (text: string) => text

describe('Wave 2 shared helpers', () => {
  it('converts decimal strings to exact minor units without floating point drift', () => {
    assert.equal(currencyDecimals('RUB'), 2)
    assert.equal(currencyDecimals('JPY'), 0)
    assert.equal(currencyDecimals('KWD'), 3)

    assert.equal(parseDecimalToMinor('1250.50', 2), '125050')
    assert.equal(parseDecimalToMinor('19.99', 2), '1999')
    assert.equal(parseDecimalToMinor('-0.05', 2), '-5')
    assert.equal(parseDecimalToMinor('1500', 0), '1500')
    assert.equal(parseDecimalToMinor('1.250', 3), '1250')
    assert.equal(parseDecimalToMinor('12.345', 2), null)
    assert.equal(parseDecimalToMinor('abc', 2), null)

    assert.equal(formatMinorDecimal('125050', 2), '1250.50')
    assert.equal(formatMinorDecimal('-5', 2), '-0.05')
    assert.equal(formatMinorDecimal('1500', 0), '1500')
    assert.equal(formatMinorDecimal('1250', 3), '1.250')
  })

  it('formats bytes, duration_ms, scaled ints, and dynamic currency columns', () => {
    assert.equal(formatBytes(512), '512 B')
    assert.equal(formatBytes(2048), '2 KB')
    assert.equal(formatBytes(1048576), '1 MB')
    assert.equal(formatDurationMs(450), '450 ms')
    assert.equal(formatDurationMs(2500), '2.5 s')
    assert.equal(formatDurationMs(125000), '2m 5s')

    assert.equal(display(2048, 'en', undefined, undefined, 'integer', 'bytes'), '2 KB')
    assert.equal(display(1500, 'en', undefined, undefined, 'integer', 'duration_ms'), '1.5 s')
    assert.equal(display(1250, 'en', undefined, undefined, 'integer', undefined, 2), '12.50')

    assert.equal(resolveFieldCurrency({ currency: 'USD', currencyColumn: 'curr' }, { curr: 'rub' }), 'RUB')
    assert.equal(resolveFieldCurrency({ currency: 'USD', currencyColumn: 'curr' }, {}), 'USD')
  })

  it('uses the exact registered role templates in a mixed catalogue', () => {
    const keys = [
      'access.manage',
      'access.roles.manage',
      'access.administrators.view',
      'access.administrators.create',
      'access.administrators.update',
      'access.administrators.delete',
      'appearance.update',
      'reports.update',
      'resource.ghost.list',
      'flint.inspector.debug',
      'flint.inspector.view',
      'resource.orders.list',
      'resource.orders.create',
      'resource.orders.update',
      'resource.orders.delete',
    ]
    const templates = permissionTemplates(keys, [
      { id: 'readonly', label: 'Read-only', keys: ['resource.orders.list'] },
      { id: 'editor', label: 'Resource editor', keys: ['resource.orders.list', 'resource.orders.create', 'resource.orders.update'] },
      { id: 'team-admin', label: 'Team administrator', keys: [
        'access.administrators.view', 'access.administrators.create', 'access.administrators.update',
        'appearance.update', 'flint.inspector.view', 'resource.orders.list', 'resource.orders.create',
        'resource.orders.update', 'resource.orders.delete',
      ] },
    ], id)
    const byId = Object.fromEntries(templates.map(t => [t.id, t.keys]))
    assert.deepEqual(byId.readonly, ['resource.orders.list'])
    assert.deepEqual(byId.editor, ['resource.orders.list', 'resource.orders.create', 'resource.orders.update'])
    assert.ok(byId['team-admin'].includes('access.administrators.view'))
    assert.ok(byId['team-admin'].includes('flint.inspector.view'))
    assert.ok(byId['team-admin'].includes('appearance.update'))
    assert.ok(!byId['team-admin'].includes('reports.update'))
    assert.ok(!byId['team-admin'].includes('access.manage'))
    assert.ok(!byId['team-admin'].includes('access.roles.manage'))
    assert.ok(!byId['team-admin'].includes('access.administrators.delete'))
    assert.ok(!byId['team-admin'].includes('flint.inspector.debug'))
  })

  it('respects granular access capabilities and builds collection action controls', () => {
    const data: AccessData = {
      snapshot: { generation: '1', members: [], roles: [], assignments: [] },
      permissions: [],
      registeredPermissions: [],
      writable: true,
      capabilities: {
        canViewRoles: true,
        canManageRoles: false,
        canViewMembers: true,
        canCreateMembers: true,
        canDeleteMembers: false,
        canManageAssignments: true,
      },
    }
    const caps = effectiveCapabilities(data)
    assert.equal(caps.canManageRoles, false)
    assert.equal(caps.canCreateMembers, true)
    assert.equal(caps.canDeleteMembers, false)
    assert.equal(caps.canManageAssignments, true)

    const ctrl = collectionActionControl({
      key: 'sync_all',
      label: 'Sync all',
      icon: 'refresh',
      confirm: true,
      url: '/admin/orders/collection-actions/sync_all',
    }, 'en')
    assert.equal(ctrl.collection, true)
    assert.deepEqual(ctrl.records, [])
    assert.equal(ctrl.confirm, true)
    assert.equal(ctrl.icon, 'refresh')
  })
})
