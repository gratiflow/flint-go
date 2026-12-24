import { useLocale, type SlotProps } from '@gratiflow/flint-react'

export default function Hint({ data }: SlotProps<{ label: string }>) {
  const { t } = useLocale()
  return <small>{data?.label ?? t('catalog.codeHint')}</small>
}
