import { describe, expect, it } from 'vitest'

import { computeParetoFrontier } from '../paretoFrontier'

type P = { id: string; x: number; y: number }
const pt = (id: string, x: number, y: number): P => ({ id, x, y })
const ids = (items: P[]) => items.map((p) => p.id)

describe('computeParetoFrontier', () => {
  it('cost chart: keeps cheapest point at each intelligence step, ordered by cost', () => {
    const points = [
      pt('cheap-dumb', 0.2, 30),
      pt('mid', 1, 55),
      pt('dominated', 2, 50), // 比 mid 贵且更笨
      pt('expensive-smart', 10, 70),
      pt('expensive-same', 12, 70), // 同分更贵
      pt('pricey-dumb', 15, 40)
    ]
    expect(ids(computeParetoFrontier(points, (p) => p.x, (p) => p.y, 'lower'))).toEqual([
      'cheap-dumb',
      'mid',
      'expensive-smart'
    ])
  })

  it('speed chart: higher x is better, result is still sorted by x ascending', () => {
    const points = [
      pt('slow-smart', 20, 70),
      pt('fast-dumb', 200, 30),
      pt('balanced', 90, 60),
      pt('dominated', 80, 50),
      pt('slower-same', 15, 70)
    ]
    expect(ids(computeParetoFrontier(points, (p) => p.x, (p) => p.y, 'higher'))).toEqual([
      'slow-smart',
      'balanced',
      'fast-dumb'
    ])
  })

  it('keeps only the best point among equal x values and ignores non-finite values', () => {
    const points = [pt('a', 1, 10), pt('b', 1, 20), pt('nan', Number.NaN, 99), pt('inf', 2, Number.POSITIVE_INFINITY)]
    expect(ids(computeParetoFrontier(points, (p) => p.x, (p) => p.y, 'lower'))).toEqual(['b'])
  })

  it('handles empty input', () => {
    expect(computeParetoFrontier([] as P[], (p) => p.x, (p) => p.y, 'higher')).toEqual([])
  })
})
