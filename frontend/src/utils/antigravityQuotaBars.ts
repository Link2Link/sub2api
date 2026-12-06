import type { AntigravityQuotaGroup, WindowStats } from '@/types'
import { usagePaceWindow, type UsagePaceWindow } from '@/utils/usagePace'

export interface QuotaBar {
  key: string
  label: string
  title: string
  utilization: number
  resetsAt: string | null
  color: 'indigo' | 'emerald' | 'purple' | 'amber'
  /** Fixed window length behind resetsAt, when known. */
  paceWindow?: UsagePaceWindow
}

export interface AntigravityWindowBar extends QuotaBar {
  /** Unrounded utilization; `utilization` is rounded for display. */
  rawUtilization: number
  /** Local usage since the window started. Only account usage carries it; monitor snapshots never do. */
  windowStats: WindowStats | null
}

// Account usage and monitor snapshots both carry the upstream quota groups.
export function antigravityWindowBars(
  groups: AntigravityQuotaGroup[] | null | undefined,
  t: (key: string) => string,
): AntigravityWindowBar[] {
  const bars: AntigravityWindowBar[] = []
  for (const group of groups ?? []) {
    const family = group.key === 'gemini' ? 'Gemini' : group.key.startsWith('gemini-argon') ? 'Argon' : 'Other'
    for (const window of group.windows ?? []) {
      const weekly = window.window === 'weekly'
      bars.push({
        key: `${group.key}-${window.window}`,
        label: t(`admin.accounts.usageWindow.antigravity${family}${weekly ? 'Weekly' : '5h'}`),
        title: group.name,
        utilization: Math.round(window.utilization ?? 0),
        rawUtilization: window.utilization ?? 0,
        resetsAt: window.resets_at ?? null,
        paceWindow: usagePaceWindow(window.window),
        windowStats: window.window_stats ?? null,
        color: family === 'Gemini' ? (weekly ? 'indigo' : 'emerald') : family === 'Argon' ? 'indigo' : weekly ? 'purple' : 'amber',
      })
    }
  }
  return bars
}
