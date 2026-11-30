import { beforeEach, describe, expect, it, vi } from 'vitest'
import { getHistory } from '../redeem'

import { generate, listClaims } from '../admin/redeem'

const { get, post } = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }))
vi.mock('../client', () => ({ apiClient: { get, post } }))

it('generates one shared code for 100 users with a seven-day deadline', async () => {
  post.mockResolvedValue({ data: [] })
  await generate(1, 'balance', 10, undefined, undefined, 7, 100)
  expect(post).toHaveBeenCalledWith('/admin/redeem-codes/generate', {
    count: 1, max_uses: 100, type: 'balance', value: 10, expires_in_days: 7
  })
})

it('loads the requested page of claims for a specific code', async () => {
  get.mockResolvedValue({ data: { items: [], total: 0 } })
  await listClaims(42, 2, 20)
  expect(get).toHaveBeenCalledWith('/admin/redeem-codes/42/claims', { params: { page: 2, page_size: 20 } })
})

describe('redemption history pagination', () => {
  beforeEach(() => vi.clearAllMocks())

  it.each([[undefined, undefined, 1, 20], [3, 50, 3, 50], [2, 100, 2, 100]])(
    'sends page %s and size %s to the server', async (page, size, expectedPage, expectedSize) => {
      const response = { items: [], total: 105, page: expectedPage, page_size: expectedSize, pages: 6 }
      get.mockResolvedValue({ data: response })
      expect(await getHistory(page, size)).toEqual(response)
      expect(get).toHaveBeenCalledWith('/redeem/history', {
        params: { page: expectedPage, page_size: expectedSize }
      })
    }
  )
})
