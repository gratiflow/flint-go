import { onScopeDispose, shallowRef, toValue, watch, type MaybeRefOrGetter } from 'vue'
import { createRelations } from '../shared/relations.ts'
import { useLocale } from './locale.ts'

export function useRelations(url?: MaybeRefOrGetter<string | undefined>) {
  const { locale } = useLocale()
  let tabs = createRelations(toValue(url))
  const manages = shallowRef(tabs.getState())
  const sync = () => { manages.value = tabs.getState() }
  let unsubscribe = tabs.subscribe(sync)
  watch(() => toValue(url), next => {
    unsubscribe()
    tabs = createRelations(next)
    sync()
    unsubscribe = tabs.subscribe(sync)
    void tabs.load()
  }, { flush: 'sync' })
  onScopeDispose(() => unsubscribe())
  watch(() => locale.value.language, () => void tabs.load(), { immediate: true })
  return { manages, refresh: () => tabs.refresh() }
}
