import { describe, expect, it, vi } from 'vitest'
import { notifyMachinesChanged, onMachinesChanged } from './machineEvents'

describe('machineEvents', () => {
  it('delivers resync flag to active listeners and defaults resync to false', () => {
    const received: Array<{ resync: boolean }> = []
    const off = onMachinesChanged((event) => {
      received.push(event)
    })

    notifyMachinesChanged()
    notifyMachinesChanged({ resync: false })
    notifyMachinesChanged({ resync: true })
    off()
    notifyMachinesChanged({ resync: true })

    expect(received).toEqual([{ resync: false }, { resync: false }, { resync: true }])
  })

  it('safely handles listeners unsubscribing during dispatch', () => {
    const second = vi.fn()
    let offFirst = () => {}
    offFirst = onMachinesChanged(() => {
      offFirst()
    })
    const offSecond = onMachinesChanged(second)

    notifyMachinesChanged({ resync: false })
    offSecond()

    expect(second).toHaveBeenCalledExactlyOnceWith({ resync: false })
  })
})
