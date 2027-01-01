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

const uploadAndSummaryExports = [
  'TusUploadSession', 'NotificationSummary', 'OperationSummary', 'useNotificationSummary', 'useOperationSummary',
]

const commandLookupTypes = [
  'CommandAttemptRef', 'CommandAttemptStorage', 'CommandLookupPayload', 'CommandLookupRequest', 'CommandLookupStatus',
]

const sharedSecretTypes = ['OneTimeSecretOptions', 'OneTimeSecretState', 'OneTimeSecretClearReason', 'SecretState']
const sharedHistoryTypes = ['HistoryLoader', 'HistoryPage']

const expectedRootExports = [
  ...listExports,
  ...uploadAndSummaryExports,
  ...commandLookupTypes,
  'TextToolProps',
  'Widget', 'DashboardWidget', 'CustomWidgetProps',
  'ResourceList', 'WidgetPage', 'WidgetPageProps', 'WidgetCommit', 'WidgetNode', 'WidgetPageController', 'useWidgetPage',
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
  'HistoryPanel', 'HistoryPanelProps', ...sharedHistoryTypes,
  'Icon',
  'MediaPreview',
  'Modal',
  'OneTimeSecret', 'useOneTimeSecret', 'OneTimeSecretProps', 'OneTimeSecretKind', 'OneTimeSecretCopy', 'SecretProps',
  ...sharedSecretTypes,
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
  'PanelFetchError',
  'PanelFetchErrorCode',
  'isPanelFetchError',
  'RequestOutcomeKind',
  'DraftGuard',
  'DraftGuardOptions',
  'DraftLeaveContext',
  'useLocale',
  'usePanelRequest',
  'PanelRequestState',
  'UsePanelRequestOptions',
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
  'createOneTimeSecret',
  'createHistory',
  'createCommandEditorState',
  'createBatchEditor',
  'createGalleryEditor',
  'createProfileForm',
  'createTreePicker',
  'claimPendingWrite',
  'classifyRequestOutcome',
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
  'OneTimeSecretController',
  'HistoryController', 'HistoryState',
  'WriteEngine',
  'ClassifiedWriteOutcome',
  'RequestOutcome',
  'RequestOutcomeInput',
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
    assert.equal(rootNames.size, 261 + sharedHistoryTypes.length + listExports.length + uploadAndSummaryExports.length, `Unexpected root exports for ${client}`)
    for (const name of expectedRootExports) {
      assert.ok(rootNames.has(name), `Missing root export ${name}`)
    }
    for (const name of excludedFromRoot) {
      assert.ok(!rootNames.has(name), `Unexpected root export ${name}; should not be on root .`)
    }

    const controllersPath = `${root}/src/${client}/controllers.ts`
    const controllerNames = namedExportNames(controllersPath)
    for (const name of [...controllerValues, ...controllerTypes, ...commandLookupTypes, ...sharedSecretTypes, ...sharedHistoryTypes, 'RequestOutcomeKind']) {
      assert.ok(controllerNames.has(name), `Missing ./controllers export ${name}`)
    }
  })
}

test('list overrides cannot remove or duplicate the feedback and refresh controls', async () => {
  const react = ts.createSourceFile('IndexPage.tsx', readFileSync(root + '/src/react/IndexPage.tsx', 'utf8'), ts.ScriptTarget.Latest, true)
  const parents: string[] = []
  function inspect(node: ts.Node) {
    if (ts.isJsxSelfClosingElement(node) && node.tagName.getText() === 'ListFeedback') {
      parents.push(ts.isJsxElement(node.parent) ? node.parent.openingElement.tagName.getText() : 'conditional')
    }
    ts.forEachChild(node, inspect)
  }
  inspect(react)
  assert.deepEqual(parents, ['section'])

  const { parse } = await import('vue/compiler-sfc')
  const template = parse(readFileSync(root + '/src/vue/ResourceListView.vue', 'utf8')).descriptor.template!
  const tags: string[] = []
  function inspectTemplate(element: { tag: string, children: unknown[] }) {
    for (const child of element.children) {
      if (!child || typeof child !== 'object' || !('tag' in child)) continue
      if (child.tag === 'ListFeedback') tags.push(element.tag)
      inspectTemplate(child as typeof element)
    }
  }
  inspectTemplate(template.ast!)
  assert.deepEqual(tags, ['section'])
})
