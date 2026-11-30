import type { AntigravityQuotaGroup } from '@/types'

export interface QuotaBar {
  key: string
  label: string
  title: string
  utilization: number
  resetsAt: string | null
  color: 'indigo' | 'emerald' | 'purple' | 'amber'
}

// Account usage and monitor snapshots both carry the upstream quota groups.
export function antigravityWindowBars(
  groups: AntigravityQuotaGroup[] | null | undefined,
  t: (key: string) => string,
): QuotaBar[] {
  const bars: QuotaBar[] = []
  for (const group of groups ?? []) {
    const family = group.key === 'gemini' ? 'Gemini' : group.key.startsWith('gemini-argon') ? 'Argon' : 'Other'
    for (const window of group.windows ?? []) {
      const weekly = window.window === 'weekly'
      bars.push({
        key: `${group.key}-${window.window}`,
        label: t(`admin.accounts.usageWindow.antigravity${family}${weekly ? 'Weekly' : '5h'}`),
        title: group.name,
        utilization: Math.round(window.utilization ?? 0),
        resetsAt: window.resets_at ?? null,
        color: family === 'Gemini' ? (weekly ? 'indigo' : 'emerald') : family === 'Argon' ? 'indigo' : weekly ? 'purple' : 'amber',
      })
    }
  }
  return bars
}
