import { useNotificationSummary } from '@gratiflow/flint-react'

export default function InboxLink() {
  const inbox = useNotificationSummary()
  return inbox && <a href={inbox.url}>Inbox · {inbox.unread} unread</a>
}
