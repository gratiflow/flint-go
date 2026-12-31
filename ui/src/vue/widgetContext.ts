import { inject, type Component, type Slots, type InjectionKey } from 'vue'
import type { WidgetPageController, WidgetSource, WidgetPageProps as BaseProps } from '../shared/widgetPage.ts'

export const WidgetController: InjectionKey<WidgetPageController> = Symbol('flint.widgetPage')
export const WidgetContext: InjectionKey<WidgetSource> = Symbol('flint.widget')
export function useWidgetPage(): WidgetPageController {
  const page = inject(WidgetController)
  if (!page) throw new Error('useWidgetPage requires a WidgetPage ancestor.')
  return page
}
export function useWidget() {
  return inject(WidgetContext, undefined)
}

export interface WidgetPageProps<T = unknown> extends BaseProps<T> {
  overrides?: Record<string, Component>
}

export const Contents = (_: unknown, { slots }: { slots: Slots }) => slots.default?.()
