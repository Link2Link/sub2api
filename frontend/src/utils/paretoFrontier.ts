/**
 * 帕累托前沿（二维）。
 *
 * - y 恒为"越高越好"（智能指数）；
 * - x 由 xBetter 指定方向：成本图为 'lower'（越便宜越好），速度图为 'higher'（越快越好）。
 *
 * 一个点被支配：存在另一个点在 x 上不差、y 上不差，且至少一项严格更好。
 * 返回前沿上的点，按 x 升序排列（便于直接连线）。
 */
export type ParetoXDirection = 'lower' | 'higher'

export function computeParetoFrontier<T>(
  items: readonly T[],
  getX: (item: T) => number,
  getY: (item: T) => number,
  xBetter: ParetoXDirection
): T[] {
  const valid = items.filter((item) => Number.isFinite(getX(item)) && Number.isFinite(getY(item)))
  // 从 x 最优的一端开始扫描；x 相同时 y 高者优先，保证同 x 只留最高点。
  const sorted = [...valid].sort((a, b) => {
    const dx = xBetter === 'lower' ? getX(a) - getX(b) : getX(b) - getX(a)
    if (dx !== 0) return dx
    return getY(b) - getY(a)
  })
  const frontier: T[] = []
  let bestY = Number.NEGATIVE_INFINITY
  for (const item of sorted) {
    const y = getY(item)
    if (y > bestY) {
      frontier.push(item)
      bestY = y
    }
  }
  return xBetter === 'lower' ? frontier : frontier.reverse()
}
