import type { WindowStats } from '@/types'

/**
 * 窗口「预计总费用」估算（账号用量单元格共用）。
 *
 * 口径：当前窗口已产生的账号口径费用 ÷ 当前使用率 × 100，即打满 100% 额度时的总费用。
 * 使用率极低时误差会被放大，因此低于 ESTIMATE_RELIABLE_UTILIZATION 的估算标记为「仅供参考」。
 */

/** 低于该使用率（%）时，估算值的误差被放大，界面以弱化样式 + 提示标注仅供参考。 */
export const ESTIMATE_RELIABLE_UTILIZATION = 5

/** 估算所需的最小窗口信息（各平台的窗口结构不同，只取这三个字段）。 */
export interface EstimableWindow {
  utilization?: number | null
  utilization_unknown?: boolean
  window_stats?: WindowStats | null
}

/** 估算打满 100% 使用率时的总费用；数据不足（无费用 / 使用率未知或为 0）时返回 null。 */
export function estimateWindowTotalCost(window?: EstimableWindow | null): number | null {
  const utilization = window?.utilization
  const currentCost = window?.window_stats?.cost
  if (
    window?.utilization_unknown ||
    typeof utilization !== 'number' ||
    typeof currentCost !== 'number' ||
    !Number.isFinite(utilization) ||
    !Number.isFinite(currentCost) ||
    utilization <= 0 ||
    currentCost <= 0
  ) {
    return null
  }

  const estimate = (currentCost * 100) / utilization
  return Number.isFinite(estimate) && estimate > 0 ? estimate : null
}

/** 估算是否基于很低的使用率（误差被放大），仅用于展示标注。 */
export function isEstimateLowConfidence(estimate: number | null, utilization: number): boolean {
  return estimate != null && utilization < ESTIMATE_RELIABLE_UTILIZATION
}
