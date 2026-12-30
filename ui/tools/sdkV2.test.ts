import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import ts from 'typescript'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('..', import.meta.url))

const listExports = [
  'ResourceListPage', 'ResourceListProps', 'useResourceList', 'ResourceListController', 'ResourceListRow',
  'ResourceListQuery', 'ResourceListFilters', 'ResourceListPager', 'ResourceListSelection', 'ResourceListViews',
  'ListCommand', 'ListHeaderActions', 'ListSearch', 'ListFilters', 'ListViews', 'ListTools', 'ListBulkActions',
  'ListResults', 'ListTable', 'ListPagination', 'ListCell', 'ListRowActions', 'ListRowSelect',
]

const expectedRootExports = [
  ...listExports,
  'readGridWorkspace',
  'saveGridWorkspace',
  'Alert',
  'Badge',
  'Button',
  'ChoicePicker',
  'CollectionActionButton',
  'CollectionActionButtonProps',
  'CollectionAction',
  'CollectionSelectionMode',
  'Drawer',
  'FileUpload',
  'FormField',
  'GalleryEditor',
  'HtmlEditor',
  'Icon',
  'MediaPreview',
  'Modal',
  'PageHeader',
  'Panel',
  'ProfileForm',
  'RecordActionButton',
  'RichTextEditor',
  'SectionEditor',
  'Shell',
  'Tabs',
  'TreePicker',
  'useCommandEditor',
  'useDraftGuard',
  'panelFetch',
  'PanelFetchOptions',
  'DraftGuard',
  'DraftGuardOptions',
  'DraftLeaveContext',
  'useLocale',
  'usePanelRequest',
  'useSectionEditor',
  'useTusUpload',
  'useWriteState',
  'FormGroup',
  'FormLayout',
  'When',
  'GridView',
  'ProfilePageProps',
  'WriteStateOptions',
  'SectionRequest',
  'CommandEditorOptions',
  'TreeNode',
  'GalleryEditorOptions',
  'BatchEditorRequestFn',
]

const controllerValues = [
  'createWriteState',
  'createSectionEditorState',
  'createCommandEditorState',
  'createBatchEditor',
  'createGalleryEditor',
  'createProfileForm',
  'createTreePicker',
  'claimPendingWrite',
  'classifyWriteReply',
  'hasOverlappingWrite',
  'pendingWritesSnapshot',
  'subscribePendingWrites',
  'focusFirstInvalid',
  'restoreFocus',
  'batchEditRowLabel',
  'formatBatchValue',
  'diffProfileValues',
  'formatProfileValue',
  'groupProfileFields',
  'buildVisibleTreeRows',
  'selectedTreeIds',
]

const controllerTypes = [
  'TreePickerController',
  'TreePickerState',
  'VisibleTreeRow',
  'GalleryEditorController',
  'GalleryEditorState',
  'GalleryDraftItem',
  'ProfileFormController',
  'ProfileFormState',
  'ProfileFormRequestFn',
  'ResolvedProfileSection',
  'BatchEditorController',
  'BatchEditorOptions',
  'BatchEditorState',
  'WriteEngine',
  'ClassifiedWriteOutcome',
  'PendingWrite',
  'FocusTarget',
]

const excludedFromRoot = [
  ...controllerValues,
  ...controllerTypes,
  'computeChartGeometry',
  'defaultChartValueFormat',
  'ChartGeometry',
]

function namedExportNames(path: string) {
  const source = ts.createSourceFile(path, readFileSync(path, 'utf8'), ts.ScriptTarget.Latest)
  return new Set(source.statements.flatMap(statement =>
    ts.isExportDeclaration(statement) && statement.exportClause && ts.isNamedExports(statement.exportClause)
      ? statement.exportClause.elements.map(element => element.name.text)
      : [],
  ))
}

for (const client of ['react', 'vue']) {
  test(`${client} public SDK retains root v2 exports and moves controllers to ./controllers`, () => {
    const rootPath = `${root}/src/${client}/index.${client === 'react' ? 'tsx' : 'ts'}`
    const rootNames = namedExportNames(rootPath)
    assert.equal(rootNames.size, 229 + listExports.length, `Unexpected root exports for ${client}`)
    for (const name of expectedRootExports) {
      assert.ok(rootNames.has(name), `Missing root export ${name}`)
    }
    for (const name of excludedFromRoot) {
      assert.ok(!rootNames.has(name), `Unexpected root export ${name}; should not be on root .`)
    }

    const controllersPath = `${root}/src/${client}/controllers.ts`
    const controllerNames = namedExportNames(controllersPath)
    for (const name of [...controllerValues, ...controllerTypes]) {
      assert.ok(controllerNames.has(name), `Missing ./controllers export ${name}`)
    }
  })
}
