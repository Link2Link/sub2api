/**
 * Admin CN providers (Kimi / Zhipu / DeepSeek) API endpoints.
 * Coding-plan rolling-window quota probe + payg balance probe.
 */

import { apiClient } from '../client'
import type { WindowStats } from '@/types'

/** 滚动用量窗口档（5 小时 / 每周），对齐后端 service.CNQuotaTier。 */
export interface CNQuotaTier {
  window: '5h' | 'weekly' | 'monthly'
  used_percent: number
  reset_at?: string
}

/** 额度探测结果（Coding Plan / OpenCode Go / Command Code），对齐后端 CNProviderQuotaProbeResult。 */
export interface CNProviderQuotaProbeResult {
  provider: string
  source?: string
  success: boolean
  credential_valid: boolean
  tiers?: CNQuotaTier[]
  plan_level?: string
  status_code?: number
  fetched_at: number
  persisted: boolean
  error?: string
  /** 同一次探测得到的余额（Command Code 积分与窗口同源），其余供应商为空。 */
  balance?: CNProviderBalanceResult
}

/** 单币种余额明细（deepseek 双币种账号含 CNY + USD 两条）。 */
export interface CNProviderBalanceEntry {
  currency: string
  balance: number
}

/** payg 余额探测结果（kimi / deepseek），对齐后端 CNProviderBalanceResult。 */
export interface CNProviderBalanceResult {
  provider: string
  success: boolean
  /** 主币种余额（balances 首条，兼容单币种展示）。 */
  balance: number
  currency?: string
  /** 多币种明细；缺省时按主币种展示。 */
  balances?: CNProviderBalanceEntry[]
  available: boolean
  status_code?: number
  fetched_at: number
  persisted: boolean
  error?: string
}

/** 查询 Coding Plan 滚动窗口用量（5h + weekly）。 */
export async function queryQuota(id: number): Promise<CNProviderQuotaProbeResult> {
  const { data } = await apiClient.get<CNProviderQuotaProbeResult>(
    `/admin/cn-providers/accounts/${id}/quota`
  )
  return data
}

/** 单个滚动窗口自窗口起点以来的本地用量（对齐后端 service.CNQuotaWindowStats）。 */
export interface CNQuotaWindowStats {
  window: '5h' | 'weekly' | 'monthly'
  start_at: string
  reset_at?: string
  window_stats: WindowStats
}

export interface CNQuotaWindowStatsResult {
  windows: CNQuotaWindowStats[]
}

/**
 * 查询滚动窗口内的本地用量（requests / tokens / cost）。
 * 只读本地用量库，不触发上游探测；窗口起点由账号 extra 的 reset_at 快照反推。
 */
export async function queryQuotaWindowStats(id: number): Promise<CNQuotaWindowStatsResult> {
  const { data } = await apiClient.get<CNQuotaWindowStatsResult>(
    `/admin/cn-providers/accounts/${id}/quota-window-stats`
  )
  return data
}

/** 查询 payg 账号余额。 */
export async function queryBalance(id: number): Promise<CNProviderBalanceResult> {
  const { data } = await apiClient.get<CNProviderBalanceResult>(
    `/admin/cn-providers/accounts/${id}/balance`
  )
  return data
}

export default {
  queryQuota,
  queryQuotaWindowStats,
  queryBalance
}
