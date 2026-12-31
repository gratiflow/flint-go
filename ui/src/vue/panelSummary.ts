import { computed, inject, provide, shallowRef, watch, type ComputedRef, type InjectionKey } from 'vue'

import type { ShellProps } from '../shared/contracts.ts'
import { createInbox, type InboxController } from '../shared/inbox.ts'
import { operationSource, type OperationCenter } from '../shared/operations.ts'
import type { NotificationSummary, OperationSummary, SummarySource } from '../shared/panelSummary.ts'
import { notificationHistory } from './inbox.ts'

export const shellInbox: InjectionKey<ComputedRef<InboxController | null>> = Symbol('flint.inbox')
const shellOperations: InjectionKey<ComputedRef<SummarySource<OperationSummary> | null>> = Symbol('flint.operations')

export function providePanelSummaries(props: ShellProps & { operationsSummary?: OperationCenter }) {
  const history = inject(notificationHistory, undefined)
  provide(shellInbox, computed(() => history?.value ?? (props.notificationCenter ? createInbox(props.notificationCenter) : null)))
  provide(shellOperations, computed(() => operationSource(props.operationCenter, props.operationsSummary)))
}

function useSummary<T>(source?: ComputedRef<SummarySource<T> | null>): ComputedRef<T | null> {
  const value = shallowRef<T | null>(null)
  if (source) watch(source, (active, _, cleanup) => {
    value.value = active?.getSummary() ?? null
    if (active) cleanup(active.subscribe(() => { value.value = active.getSummary() }))
  }, { immediate: true })
  return computed(() => value.value)
}

/** The current shell's unread count and inbox link, or null when unavailable. */
export function useNotificationSummary(): ComputedRef<NotificationSummary | null> {
  return useSummary<NotificationSummary>(inject(shellInbox, undefined))
}

/** The current shell's active and unread operation counts and link, or null when unavailable. */
export function useOperationSummary(): ComputedRef<OperationSummary | null> {
  return useSummary(inject(shellOperations, undefined))
}
