import { it, expect } from 'vitest'
import { displayMeta } from './displayMetadata'

it('only marks explicitly locked tool results, preserving the rest of the metadata', () => {
  expect(displayMeta({ sandbox_locked: 'true' })).toBeUndefined()
  expect(displayMeta({ sandbox_locked: true, tool_output: { preview: 'a' } })).toEqual({
    sandboxLocked: true,
    toolOutput: { preview: 'a' },
  })
})
