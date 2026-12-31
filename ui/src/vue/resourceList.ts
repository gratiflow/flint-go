import { useWidget } from './widgetContext.ts'
import { router } from '@inertiajs/vue3'
import { inject, onMounted, onScopeDispose, provide, shallowRef, watch, type ComputedRef, type InjectionKey, type Ref, type ShallowRef } from 'vue'

import type { ListProps, ListRecord } from '../shared/contracts.ts'
import type { Language } from '../shared/locale.ts'
import type { recordLanguagesView } from '../shared/recordLanguages.ts'
import { createResourceList, type ResourceListController } from '../shared/resourceList.ts'

interface ListPresentation {
  content: ComputedRef<ReturnType<typeof recordLanguagesView>>
  viewedID: Ref<string | undefined>
  moreTools: Ref<boolean>
  view(row: ListRecord): void
  previewImage(label: string, fullSize?: string): { label: string, open(src: string, alt: string): void }
}

interface ListContext extends ListPresentation {
  props: ListProps
  store: ReturnType<typeof createResourceList>
  snapshot: ShallowRef<ReturnType<ListContext['store']['getSnapshot']>>
  list: ResourceListController
}

const listKey: InjectionKey<ListContext> = Symbol('flint.resourceList')

export function provideResourceList(props: ListProps, language: () => Language, presentation: ListPresentation): ListContext {
  const store = createResourceList({ ...props }, router, language(), presentation.view, useWidget())
  const snapshot = shallowRef(store.getSnapshot())
  onScopeDispose(store.subscribe(() => { snapshot.value = store.getSnapshot() }))
  watch([() => ({ ...props }), language], ([next, language]) => store.sync(next, language))
  let dispose: (() => void) | undefined
  onMounted(() => { dispose = store.mount() })
  onScopeDispose(() => dispose?.())

  // Keep the injected controller stable while reading each property from the latest snapshot.
  // Avoid deep proxies so rows retain the identity used to validate commands.
  const list = new Proxy(snapshot.value.list, {
    get: (_, property) => Reflect.get(snapshot.value.list, property),
  })
  const context = { ...presentation, props, store, snapshot, list }
  provide(listKey, context)
  return context
}

export function useListContext() {
  const context = inject(listKey)
  if (!context) throw new Error('Resource list components require a ResourceListPage ancestor.')
  return context
}

export function useResourceList(): ResourceListController {
  return useListContext().list
}
