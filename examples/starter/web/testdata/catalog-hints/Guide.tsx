import { PageHeader, Panel, useLocale } from '@gratiflow/flint-react'

export default function Guide() {
  const { t } = useLocale()
  return <>
    <PageHeader title={t('catalog.guide')} />
    <Panel>{t('catalog.codeHint')}</Panel>
  </>
}
