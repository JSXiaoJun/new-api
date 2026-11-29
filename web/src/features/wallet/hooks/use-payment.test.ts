/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { toast } from 'sonner'
import { afterEach, describe, expect, test, vi } from 'vitest'

import { PAYMENT_TYPES } from '../constants'
import { EPAY_ORDER_LIMIT_MESSAGE_KEY } from '../lib/epay-rules'
import { handleEpayPaymentRejection, requestPaymentAmount } from './use-payment'

afterEach(() => {
  vi.restoreAllMocks()
})

describe('payment amount routing', () => {
  test('uses the dedicated Waffo amount calculator', async () => {
    const calls: string[] = []
    const amount = await requestPaymentAmount(120, PAYMENT_TYPES.WAFFO, {
      regular: async () => {
        calls.push('regular')
        return { success: true, data: '1' }
      },
      stripe: async () => {
        calls.push('stripe')
        return { success: true, data: '2' }
      },
      waffo: async (request) => {
        calls.push(`waffo:${request.amount}`)
        return { success: true, data: '18.75' }
      },
      waffoPancake: async () => {
        calls.push('pancake')
        return { success: true, data: '4' }
      },
    })

    expect(amount).toEqual({ amount: 18.75, fee: 0 })
    expect(calls).toEqual(['waffo:120'])
  })

  test('returns the Epay fee included in the regular amount', async () => {
    const quote = await requestPaymentAmount(10, 'alipay', {
      regular: async () => ({ success: true, data: '10.06', fee: '0.06' }),
      stripe: async () => ({ success: true, data: '2' }),
      waffo: async () => ({ success: true, data: '3' }),
      waffoPancake: async () => ({ success: true, data: '4' }),
    })

    expect(quote).toEqual({ amount: 10.06, fee: 0.06 })
  })

  test('treats a zero fee as merchant paid', async () => {
    const quote = await requestPaymentAmount(100, 'alipay', {
      regular: async () => ({ success: true, data: '100.00', fee: '0.00' }),
      stripe: async () => ({ success: true, data: '2' }),
      waffo: async () => ({ success: true, data: '3' }),
      waffoPancake: async () => ({ success: true, data: '4' }),
    })

    expect(quote).toEqual({ amount: 100, fee: 0 })
  })
})

describe('Epay checkout rejections', () => {
  test('returns an amount rejection for the form instead of a toast', () => {
    const toastError = vi.spyOn(toast, 'error').mockImplementation(() => '')
    const message = handleEpayPaymentRejection({
      message_key: 'Amount must be a whole number',
    })

    expect(message).toEqual({ key: 'Amount must be a whole number' })
    expect(toastError).not.toHaveBeenCalled()
  })

  test('toasts the order limit with the time it lifts', () => {
    const toastError = vi.spyOn(toast, 'error').mockImplementation(() => '')
    const message = handleEpayPaymentRejection({
      message_key: EPAY_ORDER_LIMIT_MESSAGE_KEY,
      message_params: { release_at: 1_800_000_000, remaining_minutes: 5 },
    })

    expect(message).toBeNull()
    expect(toastError).toHaveBeenCalledWith(
      expect.stringMatching(
        /^Create orders too frequently\. Please contact the administrator to lift the limit\. The limit lifts automatically at \d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}\.$/
      )
    )
  })
})
