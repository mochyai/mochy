import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { locale, setLocalePreference } from '@/shared/i18n'
import MessageTimeSeparator from './MessageTimeSeparator.vue'
import {
  TIME_SEPARATOR_GAP_MS,
  formatTimeSeparatorLabel,
  shouldShowTimeSeparator,
} from './messageTimeSeparator'

const at = (iso: string) => ({ timestamp: new Date(iso).getTime() })
const clock = (ts: number, loc = locale.value) =>
  new Date(ts).toLocaleTimeString(loc, { hour: '2-digit', minute: '2-digit' })

describe('shouldShowTimeSeparator', () => {
  it('shows before the first message', () => {
    expect(shouldShowTimeSeparator(undefined, at('2026-10-10T09:00:00'))).toBe(true)
  })

  it('hides within five minutes, including exactly five', () => {
    const prev = at('2026-10-10T09:00:00')
    expect(shouldShowTimeSeparator(prev, at('2026-10-10T09:00:00'))).toBe(false)
    expect(shouldShowTimeSeparator(prev, at('2026-10-10T09:04:59'))).toBe(false)
    expect(
      shouldShowTimeSeparator(prev, { timestamp: prev.timestamp + TIME_SEPARATOR_GAP_MS })
    ).toBe(false)
  })

  it('shows once the gap is longer than five minutes', () => {
    const prev = at('2026-10-10T09:00:00')
    expect(
      shouldShowTimeSeparator(prev, { timestamp: prev.timestamp + TIME_SEPARATOR_GAP_MS + 1 })
    ).toBe(true)
    expect(shouldShowTimeSeparator(prev, at('2026-10-11T09:00:00'))).toBe(true)
  })

  it('never labels a message without a usable timestamp', () => {
    const prev = at('2026-10-10T09:00:00')
    expect(shouldShowTimeSeparator(undefined, { timestamp: 0 })).toBe(false)
    expect(shouldShowTimeSeparator(prev, { timestamp: Number.NaN })).toBe(false)
    expect(shouldShowTimeSeparator(prev, { timestamp: undefined as unknown as number })).toBe(false)
  })

  it('anchors the next timed message after an untimed one', () => {
    expect(shouldShowTimeSeparator({ timestamp: 0 }, at('2026-10-10T09:00:00'))).toBe(true)
  })
})

describe('formatTimeSeparatorLabel', () => {
  const now = new Date('2026-10-10T18:00:00').getTime()

  it('shows only the clock time for today', () => {
    const ts = new Date('2026-10-10T09:44:00').getTime()
    expect(formatTimeSeparatorLabel(ts, now)).toBe(clock(ts))
  })

  it('prefixes the date for another day, even under 24 hours ago', () => {
    const ts = new Date('2026-10-09T23:30:00').getTime()
    const label = formatTimeSeparatorLabel(ts, now)
    const day = new Date(ts).toLocaleDateString(locale.value, { month: 'short', day: 'numeric' })
    expect(label).toBe(`${day} ${clock(ts)}`)
  })

  it('adds the year for another year', () => {
    const ts = new Date('2025-12-31T22:00:00').getTime()
    const label = formatTimeSeparatorLabel(ts, now)
    expect(label).toContain('2025')
    expect(label.endsWith(clock(ts))).toBe(true)
  })

  it('formats dates and clock times using active English locale', () => {
    setLocalePreference('en')
    const ts = new Date('2026-10-09T23:30:00').getTime()
    const day = new Date(ts).toLocaleDateString('en', { month: 'short', day: 'numeric' })
    expect(formatTimeSeparatorLabel(ts, now)).toBe(`${day} ${clock(ts, 'en')}`)
  })
})

describe('MessageTimeSeparator', () => {
  it('renders the label alone as a machine-readable time, with no rules beside it', () => {
    const ts = Date.now()
    const wrapper = mount(MessageTimeSeparator, { props: { timestamp: ts } })
    const time = wrapper.get('time')
    expect(time.text()).toBe(clock(ts))
    expect(time.attributes('datetime')).toBe(new Date(ts).toISOString())
    expect(wrapper.element.children).toHaveLength(1)
  })
})
