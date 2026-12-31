import type { ComponentType } from 'react'

import { pageShell, type PageProps } from '../shared/page.ts'
import { useLocale } from './locale.ts'
import { Shell } from './Shell.tsx'

export function customPage(Content: ComponentType<PageProps<unknown>>) {
  return function CustomPage(props: PageProps<unknown>) {
    const { language } = useLocale()
    return <Shell {...pageShell(props, language)}><Content {...props} /></Shell>
  }
}
