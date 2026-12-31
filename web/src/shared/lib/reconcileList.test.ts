import { describe, expect, it } from 'vitest'
import { reactive } from 'vue'
import { deepEqualValue, patchRecordInPlace, reconcileKeyedList } from './reconcileList'

interface Item {
  id: string
  name: string
  size?: number
  meta?: { tags: string[]; active?: boolean }
}

describe('reconcileList', () => {
  it('compares primitives, arrays, and plain objects structurally', () => {
    expect(deepEqualValue(1, 1)).toBe(true)
    expect(deepEqualValue(NaN, NaN)).toBe(true)
    expect(deepEqualValue([1, { a: 'x' }], [1, { a: 'x' }])).toBe(true)
    expect(deepEqualValue([1, { a: 'x' }], [1, { a: 'y' }])).toBe(false)
    expect(deepEqualValue({ a: 1 }, { a: 1, b: undefined })).toBe(false)
  })

  it('patches only changed fields in place and removes stale optional keys', () => {
    const target: Item = reactive({
      id: 'a',
      name: 'alpha',
      size: 10,
      meta: { tags: ['one'], active: true },
    })

    expect(
      patchRecordInPlace(target, {
        id: 'a',
        name: 'alpha',
        size: 10,
        meta: { tags: ['one'], active: true },
      })
    ).toBe(false)

    expect(
      patchRecordInPlace(target, {
        id: 'a',
        name: 'alpha-2',
        meta: { tags: ['one', 'two'] },
      })
    ).toBe(true)
    expect(target).toEqual({
      id: 'a',
      name: 'alpha-2',
      meta: { tags: ['one', 'two'] },
    })
    expect('size' in target).toBe(false)
  })

  it('keeps array and item references untouched when snapshot is identical', () => {
    const a: Item = { id: '1', name: 'a', size: 1 }
    const b: Item = { id: '2', name: 'b', size: 2 }
    const current = [a, b]

    const res = reconcileKeyedList(
      current,
      [
        { id: '1', name: 'a', size: 1 },
        { id: '2', name: 'b', size: 2 },
      ],
      (item) => item.id
    )

    expect(res).toBe(current)
    expect(res[0]).toBe(a)
    expect(res[1]).toBe(b)
  })

  it('mutates changed item in place without replacing array or sibling references', () => {
    const a: Item = { id: '1', name: 'a', size: 1 }
    const b: Item = { id: '2', name: 'b', size: 2 }
    const current = [a, b]

    const res = reconcileKeyedList(
      current,
      [
        { id: '1', name: 'a', size: 1 },
        { id: '2', name: 'b', size: 99 },
      ],
      (item) => item.id
    )

    expect(res).toBe(current)
    expect(res[0]).toBe(a)
    expect(res[1]).toBe(b)
    expect(b.size).toBe(99)
  })

  it('reuses surviving item references across insertions, removals, and reorders', () => {
    const a: Item = { id: '1', name: 'a' }
    const b: Item = { id: '2', name: 'b' }
    const current = [a, b]

    const res = reconcileKeyedList(
      current,
      [
        { id: '2', name: 'b-updated' },
        { id: '3', name: 'c' },
      ],
      (item) => item.id
    )

    expect(res).not.toBe(current)
    expect(res).toHaveLength(2)
    expect(res[0]).toBe(b)
    expect(b.name).toBe('b-updated')
    expect(res[1]).toEqual({ id: '3', name: 'c' })
  })
})
