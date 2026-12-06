/**
 * Steady-pace reference for fixed quota windows, mirroring nyro's usage pace.
 *
 * It marks how much of the window would be used right now if the quota were
 * consumed evenly from window start to reset. The fill left of the marker means
 * usage is behind that pace; past the marker means it is ahead.
 */

export type UsagePaceWindow = '5h' | '7d' | '30d'

const HOUR_MS = 3_600_000
const DAY_MS = 24 * HOUR_MS

const WINDOW_MS: Record<UsagePaceWindow, number> = {
  '5h': 5 * HOUR_MS,
  '7d': 7 * DAY_MS,
  // Monthly limits reset on 30-day rolling or calendar-month boundaries; a 30-day
  // window keeps the reference within about one day of either.
  '30d': 30 * DAY_MS,
}

// Window tokens carried by usage snapshots and monitor tiers.
const WINDOW_ALIASES = new Map<string, UsagePaceWindow>([
  ['5h', '5h'],
  ['7d', '7d'],
  ['weekly', '7d'],
  ['7d-sonnet', '7d'],
  ['7d-fable', '7d'],
  ['30d', '30d'],
  ['monthly', '30d'],
])

/** Map a snapshot window token to a pace window; unknown tokens have no reference. */
export function usagePaceWindow(token: string | null | undefined): UsagePaceWindow | undefined {
  return token ? WINDOW_ALIASES.get(token) : undefined
}

/**
 * Even-consumption position (0-100) at `now`, walking one window back from the
 * reset time. Null when the reset time is unknown or has passed, because an
 * expired snapshot says nothing about the window now running.
 */
export function steadyPacePercent(
  resetsAt: string | null | undefined,
  window: UsagePaceWindow | null | undefined,
  now: number,
): number | null {
  if (!resetsAt || !window || !Number.isFinite(now)) return null
  const resetMs = Date.parse(resetsAt)
  if (!Number.isFinite(resetMs)) return null
  const remaining = resetMs - now
  if (remaining <= 0) return null
  const windowMs = WINDOW_MS[window]
  if (remaining >= windowMs) return 0
  return ((windowMs - remaining) / windowMs) * 100
}
