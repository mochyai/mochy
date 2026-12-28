/** Keys for a radio group or listbox that is one tab stop (only the chosen option, else the
 *  first, has tabindex 0): arrows move focus, Home and End go to the ends. A radio is chosen
 *  as it takes focus, by its own click; an option only takes focus, since choosing one may
 *  also close its sheet. Bind it on the group's keydown. */
export const rovingKey = (e: KeyboardEvent) => {
  const group = e.currentTarget as HTMLElement
  const items = [...group.querySelectorAll<HTMLElement>('[role=radio], [role=option]')]
  const from = items.indexOf(document.activeElement as HTMLElement)
  if (from < 0) return
  const n = items.length
  const steps: Record<string, number> = {
    ArrowDown: from + 1,
    ArrowRight: from + 1,
    ArrowUp: from - 1,
    ArrowLeft: from - 1,
    Home: 0,
    End: n - 1,
  }
  const to = steps[e.key]
  if (to === undefined) return
  e.preventDefault()
  const radio = items[from]?.getAttribute('role') === 'radio'
  // Radios wrap round; a listbox stops at its ends.
  const item = items[radio ? (to + n) % n : Math.min(Math.max(to, 0), n - 1)]
  if (!item) return
  item.focus()
  if (radio && item.getAttribute('aria-checked') !== 'true') item.click()
}
