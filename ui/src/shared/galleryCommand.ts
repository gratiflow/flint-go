import type { CommandEditorOptions, CommandLookupStatus } from './commandEditor.ts'
import { panelRequest, postPanelCommand } from './panelRequest.ts'

export type GalleryRoutes = { preview: string; apply: string; lookup?: string }

export function galleryCommand(routes: GalleryRoutes, onCommitted?: (quantity: number) => void): CommandEditorOptions {
  const command: CommandEditorOptions = {
    async preview({ values, signal }) {
      const { response, data } = await panelRequest<{ summary?: string; version?: string }>(routes.preview,
        { method: 'POST', body: values, signal })
      return { status: response.status, headers: response.headers, data }
    },
    async apply({ values, signal, requestId, version }) {
      const { response, data } = await postPanelCommand<{ applied?: boolean }>(routes.apply,
        { ...values, requestId, version }, signal)
      return { status: response.status, headers: response.headers, data }
    },
  }
  const { lookup } = routes
  if (lookup !== undefined) {
    command.target = 'gallery:stock'
    command.lookup = async ({ requestId, version, signal }) => {
      const { response, data } = await panelRequest<{ status?: CommandLookupStatus; quantity?: number; message?: string }>(
        lookup + '?requestId=' + encodeURIComponent(requestId) + '&version=' + encodeURIComponent(version), { signal })
      if (!signal.aborted && response.ok && data?.status === 'committed' && typeof data.quantity === 'number') {
        onCommitted?.(data.quantity)
      }
      return { status: response.status, headers: response.headers, data }
    }
  }
  return command
}
