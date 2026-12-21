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
import { act, cleanup, renderHook } from '@testing-library/react'
import { afterEach, describe, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { usePayment } from '../use-payment'

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

function mockAmountQuote() {
  return vi.spyOn(api, 'post').mockImplementation(async (_url, data) => {
    const amount = (data as { amount: number }).amount
    return { data: { success: true, data: String(amount) } } as never
  })
}

describe('custom amount quote requests', () => {
  test('sends one quote for the final amount after rapid edits', async () => {
    vi.useFakeTimers()
    const post = mockAmountQuote()
    const { result } = renderHook(() => usePayment())

    act(() => {
      result.current.scheduleCalculatePaymentAmount(10, 'alipay')
      result.current.scheduleCalculatePaymentAmount(25, 'alipay')
      result.current.scheduleCalculatePaymentAmount(120, 'alipay')
    })
    expect(post).not.toHaveBeenCalled()

    await act(async () => {
      await vi.advanceTimersByTimeAsync(299)
    })
    expect(post).not.toHaveBeenCalled()

    await act(async () => {
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(post).toHaveBeenCalledTimes(1)
    expect(post).toHaveBeenCalledWith(
      '/api/user/amount',
      { amount: 120 },
      { skipBusinessError: true }
    )
    expect(result.current.amount).toBe(120)
  })

  test('an immediate method quote cancels a pending edit preview', async () => {
    vi.useFakeTimers()
    const post = mockAmountQuote()
    const { result } = renderHook(() => usePayment())

    act(() => {
      result.current.scheduleCalculatePaymentAmount(50, 'alipay')
    })
    await act(async () => {
      await result.current.calculatePaymentAmount(70, 'stripe')
    })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(500)
    })

    expect(post).toHaveBeenCalledTimes(1)
    expect(post).toHaveBeenCalledWith(
      '/api/user/stripe/amount',
      { amount: 70 },
      { skipBusinessError: true }
    )
  })

  test('ignores a slower quote that a newer quote replaced', async () => {
    vi.useFakeTimers()
    let resolveFirstQuote: (value: unknown) => void = () => undefined
    const firstQuote = new Promise((resolve) => {
      resolveFirstQuote = resolve
    })
    vi.spyOn(api, 'post')
      .mockImplementationOnce(() => firstQuote as never)
      .mockImplementationOnce(
        async () => ({ data: { success: true, data: '20' } }) as never
      )
    const { result } = renderHook(() => usePayment())

    act(() => {
      result.current.scheduleCalculatePaymentAmount(10, 'alipay')
    })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(300)
    })
    act(() => {
      result.current.scheduleCalculatePaymentAmount(20, 'alipay')
    })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(300)
    })
    expect(result.current.amount).toBe(20)

    await act(async () => {
      resolveFirstQuote({ data: { success: true, data: '10' } })
      await Promise.resolve()
    })
    expect(result.current.amount).toBe(20)
  })
})
