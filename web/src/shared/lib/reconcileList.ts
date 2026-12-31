const isPlainObject = (value: unknown): value is Record<string, unknown> => {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false
  const proto = Object.getPrototypeOf(value)
  return proto === Object.prototype || proto === null
}

/**
 * Structural equality for JSON-like API payload fields (primitives, arrays, plain objects).
 */
export function deepEqualValue(a: unknown, b: unknown): boolean {
  if (Object.is(a, b)) return true
  if (typeof a !== typeof b || a === null || b === null) return false
  if (Array.isArray(a) || Array.isArray(b)) {
    if (!Array.isArray(a) || !Array.isArray(b) || a.length !== b.length) return false
    for (let i = 0; i < a.length; i += 1) {
      if (!deepEqualValue(a[i], b[i])) return false
    }
    return true
  }
  if (isPlainObject(a) && isPlainObject(b)) {
    const aKeys = Object.keys(a)
    const bKeys = Object.keys(b)
    if (aKeys.length !== bKeys.length) return false
    for (const key of aKeys) {
      if (!Object.prototype.hasOwnProperty.call(b, key)) return false
      if (!deepEqualValue(a[key], b[key])) return false
    }
    return true
  }
  return false
}

/**
 * Mutates `target` in place to match `source`, touching only keys whose values changed
 * (and deleting keys absent from `source`). Returns `true` iff at least one property changed.
 */
export function patchRecordInPlace<T extends object>(target: T, source: T): boolean {
  const dst = target as Record<string, unknown>
  const src = source as Record<string, unknown>
  let mutated = false

  for (const key of Object.keys(dst)) {
    if (!Object.prototype.hasOwnProperty.call(src, key)) {
      delete dst[key]
      mutated = true
    }
  }

  for (const key of Object.keys(src)) {
    const nextVal = src[key]
    if (!Object.prototype.hasOwnProperty.call(dst, key) || !deepEqualValue(dst[key], nextVal)) {
      dst[key] = nextVal
      mutated = true
    }
  }

  return mutated
}

/**
 * Reconciles an existing reactive list with a freshly fetched snapshot by stable key:
 * - Preserves existing item object references when keys match, patching only changed fields in place.
 * - Returns `current` unchanged when membership and order are identical so reactive assignments
 *   become no-ops and callers can compare `next !== current`.
 */
export function reconcileKeyedList<T extends object>(
  current: T[],
  incoming: readonly T[],
  keyOf: (item: T) => string
): T[] {
  const byKey = new Map<string, T>()
  for (const item of current) {
    const key = keyOf(item)
    if (!byKey.has(key)) byKey.set(key, item)
  }

  let arrayChanged = incoming.length !== current.length
  const next: T[] = new Array(incoming.length)

  for (let i = 0; i < incoming.length; i += 1) {
    const incomingItem = incoming[i]
    if (!incomingItem) continue
    const key = keyOf(incomingItem)
    const prev = byKey.get(key)
    if (prev) {
      byKey.delete(key)
      patchRecordInPlace(prev, incomingItem)
      next[i] = prev
      if (!arrayChanged && current[i] !== prev) {
        arrayChanged = true
      }
    } else {
      next[i] = incomingItem
      arrayChanged = true
    }
  }

  return arrayChanged ? next : current
}
