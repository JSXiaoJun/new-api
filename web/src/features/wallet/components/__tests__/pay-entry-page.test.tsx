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
import { act, cleanup, render, screen } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, describe, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { PayEntryPage } from '../pay-entry-page'

vi.mock('@tanstack/react-router', async (importOriginal) => {
  const actual =
    await importOriginal<typeof import('@tanstack/react-router')>()
  return {
    ...actual,
    Link: (props: { to: string; children?: ReactNode }) => (
      <a href={props.to}>{props.children}</a>
    ),
  }
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

function sessionWaiting() {
  return {
    data: {
      success: true,
      data: { state: 'waiting', expires_in: 60, money: 10 },
    },
  } as never
}

describe('PayEntryPage status polling', () => {
  test('stops polling after the scanned code expires', async () => {
    vi.useFakeTimers()
    const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (String(url).endsWith('/session')) return sessionWaiting()
      return {
        data: {
          success: true,
          data: { state: 'expired', money: 10 },
        },
      } as never
    })
    render(<PayEntryPage token='scan-token' />)
    await act(async () => {
      await Promise.resolve()
    })
    expect(get).toHaveBeenCalledTimes(1)

    await act(async () => {
      await vi.advanceTimersByTimeAsync(3000)
    })
    expect(get).toHaveBeenCalledTimes(2)
    expect(screen.getByText('This QR code is no longer valid.')).toBeVisible()

    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000)
    })
    expect(get).toHaveBeenCalledTimes(2)
  })

  test('retries a failed status check less often while the code is still valid', async () => {
    vi.useFakeTimers()
    let statusCalls = 0
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (String(url).endsWith('/session')) return sessionWaiting()
      statusCalls += 1
      if (statusCalls === 1) throw new Error('rate limited')
      return {
        data: {
          success: true,
          data: { state: 'expired', money: 10 },
        },
      } as never
    })
    render(<PayEntryPage token='scan-token' />)
    await act(async () => {
      await Promise.resolve()
    })

    await act(async () => {
      await vi.advanceTimersByTimeAsync(3000)
    })
    expect(statusCalls).toBe(1)

    await act(async () => {
      await vi.advanceTimersByTimeAsync(14_999)
    })
    expect(statusCalls).toBe(1)

    await act(async () => {
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(statusCalls).toBe(2)
    expect(screen.getByText('This QR code is no longer valid.')).toBeVisible()
  })
})
