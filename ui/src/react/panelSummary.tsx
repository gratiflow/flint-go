import { createContext, useContext, useMemo, useSyncExternalStore, type Context, type ReactNode } from 'react'

import { createInbox, type InboxController, type NotificationCenter } from '../shared/inbox.ts'
import { operationSource, type OperationCenter } from '../shared/operations.ts'
import type { NotificationSummary, OperationSummary, SummarySource } from '../shared/panelSummary.ts'

export const NotificationHistory: Context<InboxController | undefined> = createContext<InboxController | undefined>(undefined)
export const ShellInbox: Context<InboxController | null> = createContext<InboxController | null>(null)
const ShellOperations = createContext<SummarySource<OperationSummary> | null>(null)

export function PanelSummaries({ inbox, operations, current, children }: {
  inbox?: NotificationCenter
  operations?: OperationCenter
  current?: OperationSummary
  children: ReactNode
}) {
  const history = useContext(NotificationHistory)
  const notifications = useMemo(() => history ?? (inbox ? createInbox(inbox) : null), [history, inbox])
  const jobs = useMemo(() => operationSource(operations, current), [operations, current])
  return <ShellInbox.Provider value={notifications}>
    <ShellOperations.Provider value={jobs}>{children}</ShellOperations.Provider>
  </ShellInbox.Provider>
}

const empty = () => null
const idle = () => () => {}

function useSummary<T>(source: SummarySource<T> | null): T | null {
  const snapshot = source?.getSummary ?? empty
  return useSyncExternalStore(source?.subscribe ?? idle, snapshot, snapshot)
}

/** The current shell's unread count and inbox link, or null when unavailable. */
export function useNotificationSummary(): NotificationSummary | null {
  return useSummary(useContext(ShellInbox))
}

/** The current shell's active and unread operation counts and link, or null when unavailable. */
export function useOperationSummary(): OperationSummary | null {
  return useSummary(useContext(ShellOperations))
}
