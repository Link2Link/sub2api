import { describe, expect, it } from 'vitest'
import { steadyPacePercent, usagePaceWindow } from '../usagePace'

const NOW = Date.parse('2026-12-06T12:00:00Z')
const HOUR = 3_600_000
const DAY = 24 * HOUR

const resetIn = (ms: number) => new Date(NOW + ms).toISOString()

describe('steadyPacePercent', () => {
  it.each([
    ['5h', 5 * HOUR],
    ['7d', 7 * DAY],
    ['30d', 30 * DAY],
  ] as const)('walks one %s window back from the reset time', (window, length) => {
    expect(steadyPacePercent(resetIn(length), window, NOW)).toBe(0)
    expect(steadyPacePercent(resetIn(length * 0.75), window, NOW)).toBeCloseTo(25)
    expect(steadyPacePercent(resetIn(length / 2), window, NOW)).toBeCloseTo(50)
    expect(steadyPacePercent(resetIn(1), window, NOW)).toBeCloseTo(100)
  })

  it('clamps a reset further than one window away to the window start', () => {
    expect(steadyPacePercent(resetIn(31 * DAY), '30d', NOW)).toBe(0)
  })

  it('hides the reference once the reset time has passed', () => {
    expect(steadyPacePercent(resetIn(0), '5h', NOW)).toBeNull()
    expect(steadyPacePercent(resetIn(-HOUR), '7d', NOW)).toBeNull()
  })

  it.each([
    [undefined, '5h'],
    [null, '7d'],
    ['', '7d'],
    ['not-a-date', '7d'],
    [resetIn(HOUR), undefined],
  ] as const)('returns null without a usable reset time or window (%s, %s)', (resetsAt, window) => {
    expect(steadyPacePercent(resetsAt, window, NOW)).toBeNull()
  })

  it('rejects an invalid clock instead of returning NaN', () => {
    expect(steadyPacePercent(resetIn(HOUR), '5h', Number.NaN)).toBeNull()
  })
})

describe('usagePaceWindow', () => {
  it.each([
    ['5h', '5h'],
    ['7d', '7d'],
    ['weekly', '7d'],
    ['7d-sonnet', '7d'],
    ['7d-fable', '7d'],
    ['30d', '30d'],
    ['monthly', '30d'],
  ])('maps %s to %s', (token, window) => {
    expect(usagePaceWindow(token)).toBe(window)
  })

  it.each(['1d', 'daily', 'total', '24h', 'constructor', '__proto__', '', null, undefined])(
    'has no reference for %s',
    (token) => {
      expect(usagePaceWindow(token)).toBeUndefined()
    }
  )
})
