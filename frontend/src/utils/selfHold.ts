import type { Account } from '@/types'

export function isSelfHold(account: Pick<Account, 'platform' | 'type' | 'credentials'>) {
  return account.platform === 'anthropic' && account.type === 'apikey' && account.credentials?.account_mode === 'selfhold'
}

export function selfHoldPanelForm(credentials?: Account['credentials']) {
  return {
    url: typeof credentials?.selfhold_panel_url === 'string' ? credentials.selfhold_panel_url : '',
    username: typeof credentials?.selfhold_panel_username === 'string' ? credentials.selfhold_panel_username : '',
    password: ''
  }
}

export function selfHoldCredentials(panel: ReturnType<typeof selfHoldPanelForm>) {
  return {
    account_mode: 'selfhold',
    selfhold_panel_url: panel.url.trim().replace(/\/+$/, ''),
    selfhold_panel_username: panel.username.trim(),
    ...(panel.password ? { selfhold_panel_password: panel.password } : {})
  }
}
