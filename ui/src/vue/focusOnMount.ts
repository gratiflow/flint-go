// Native autofocus is unreliable for fields inserted after the document loads.
export const vFocusOnMount = {
  mounted(element: HTMLElement, { value }: { value?: boolean }) {
    if (value) element.focus()
  },
}
