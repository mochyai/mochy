const MENU_ITEM_SELECTOR = '[role="menuitem"]:not([disabled]):not([aria-disabled="true"])'

/** Returns all enabled menuitem elements within a `[role="menu"]` container. */
export function menuItemsOf(menu: HTMLElement | null | undefined): HTMLElement[] {
  if (!menu) return []
  return Array.from(menu.querySelectorAll<HTMLElement>(MENU_ITEM_SELECTOR))
}

/** Moves focus to the first enabled menuitem when a menu opens. */
export function focusFirstMenuItem(menu: HTMLElement | null | undefined) {
  menuItemsOf(menu)[0]?.focus({ preventScroll: true })
}

/**
 * Standard WAI-ARIA Menu Button keyboard behavior on a `[role="menu"]` container:
 * - ArrowDown / ArrowUp / Home / End move focus across enabled menuitems.
 * - Escape stops propagation (so outer double-Esc / drawers do not fire), closes the
 *   menu, and restores focus to the trigger button.
 * - Tab closes the menu cleanly without trapping focus.
 */
export function handleMenuKeydown(
  event: KeyboardEvent,
  onClose: () => void,
  restoreFocus?: () => void
) {
  if (event.isComposing) return

  if (event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    onClose()
    restoreFocus?.()
    return
  }

  if (event.key === 'Tab') {
    onClose()
    return
  }

  if (
    event.key !== 'ArrowDown' &&
    event.key !== 'ArrowUp' &&
    event.key !== 'Home' &&
    event.key !== 'End'
  ) {
    return
  }

  const menu = event.currentTarget instanceof HTMLElement ? event.currentTarget : null
  const items = menuItemsOf(menu)
  if (!items.length) return

  event.preventDefault()
  const activeIndex = items.indexOf(document.activeElement as HTMLElement)

  let nextIndex = 0
  if (event.key === 'Home') {
    nextIndex = 0
  } else if (event.key === 'End') {
    nextIndex = items.length - 1
  } else if (event.key === 'ArrowDown') {
    nextIndex = activeIndex < 0 ? 0 : (activeIndex + 1) % items.length
  } else {
    nextIndex = activeIndex <= 0 ? items.length - 1 : activeIndex - 1
  }

  items[nextIndex]?.focus({ preventScroll: true })
}
