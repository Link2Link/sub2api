export function formatPlatformNote(note: string | null | undefined, t: (key: string) => string): string {
  return note === 'Standard' ? t('admin.accounts.openai.serviceTierStandard') : note ?? ''
}
