export type OpenAIServiceTier = 'inherit' | 'default' | 'priority' | 'ultrafast'

export function readOpenAIServiceTier(value: unknown): OpenAIServiceTier {
  return value === 'default' || value === 'priority' || value === 'ultrafast' ? value : 'inherit'
}

export function applyOpenAIServiceTier(extra: Record<string, unknown>, tier: OpenAIServiceTier) {
  if (tier === 'inherit') {
    delete extra.openai_service_tier
  } else {
    extra.openai_service_tier = tier
  }
}
