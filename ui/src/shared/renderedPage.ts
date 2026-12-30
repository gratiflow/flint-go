// During a refused same-document traversal the address bar can precede
// popstate. Only this precise, temporary address still owns the old editor.
let correcting: { source: string, address: string, restored: Promise<void> } | undefined

export function trackHistoryCorrection(source: string, restored: Promise<void>) {
  const correction = { source, address: window.location.href, restored }
  correcting = correction
  void restored.then(() => {
    if (correcting === correction) correcting = undefined
  })
}

export function pendingHistoryCorrection() {
  return correcting?.restored
}

export function renderedPageHref() {
  const address = typeof window === 'undefined' ? '' : window.location.href
  return correcting && correcting.address === address ? correcting.source : address
}
