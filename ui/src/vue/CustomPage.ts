import { defineComponent, h, type DefineComponent } from 'vue'

import { pageShell, type PageProps } from '../shared/page.ts'
import { useLocale } from './locale.ts'
import Shell from './Shell.vue'

export function customPage(component: DefineComponent) {
  // An SFC declaring only its own props must not leak other Inertia props
  // into the attributes of its root element.
  const content = { ...component, inheritAttrs: false } as DefineComponent
  return defineComponent({
    name: 'FlintCustomPage',
    inheritAttrs: false,
    setup(_, { attrs }) {
      const { locale } = useLocale()
      return () => h(Shell, pageShell(attrs as unknown as PageProps<unknown>, locale.value.language), {
        default: () => h(content, { ...attrs }),
      })
    },
  })
}
