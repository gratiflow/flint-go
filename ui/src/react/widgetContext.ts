import { createContext, useContext } from 'react'
import type { WidgetPageController, WidgetSource } from '../shared/widgetPage.ts'

export const WidgetController = createContext<WidgetPageController | null>(null)
export const WidgetContext = createContext<WidgetSource | undefined>(undefined)
export function useWidgetPage(): WidgetPageController {
  const page = useContext(WidgetController)
  if (!page) throw new Error('useWidgetPage requires a WidgetPage ancestor.')
  return page
}
export function useWidget() {
  return useContext(WidgetContext)
}
