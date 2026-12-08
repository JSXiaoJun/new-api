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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance, type i18n } from 'i18next'
import { useState } from 'react'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import type { EpayOrderLimitedUser } from '../payment-abnormal-api'
import {
  PaymentAbnormalSection,
  type PaymentAbnormalValues,
} from '../payment-abnormal-section'

const defaults: PaymentAbnormalValues = {
  enabled: true,
  windowMinutes: 60,
  maxUnpaid: 3,
}

const payerBanDefaults = {
  enabled: false,
  maxPayers: 3,
  windowDays: 30,
  message: '',
  channels: ['wxpay', 'alipay'] as ('wxpay' | 'alipay')[],
}

const limitedUser: EpayOrderLimitedUser = {
  user_id: 42,
  username: 'alice',
  display_name: 'Alice',
  unpaid_count: 3,
  last_order_at: 1_800_000_000,
  release_at: 1_800_003_600,
  released: false,
  last_released_at: 0,
}

let testI18n: i18n

function Fixture() {
  const [container, setContainer] = useState<HTMLDivElement | null>(null)
  const [client] = useState(
    () =>
      new QueryClient({
        defaultOptions: {
          queries: { retry: false },
          mutations: { retry: false },
        },
      })
  )
  return (
    <I18nextProvider i18n={testI18n}>
      <QueryClientProvider client={client}>
        <div ref={setContainer} />
        <SettingsPageProvider actionsContainer={container}>
          <PaymentAbnormalSection
            defaultValues={defaults}
            payerBanDefaults={payerBanDefaults}
          />
        </SettingsPageProvider>
      </QueryClientProvider>
    </I18nextProvider>
  )
}

function paged<T>(items: T[]) {
  return { data: { success: true, data: { items, total: items.length } } }
}

/** Serves the two lists; users is read at call time so tests can change it. */
function mockLists(state: { users: EpayOrderLimitedUser[] }) {
  return vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    if (url === '/api/user/topup/pay-limits') return paged(state.users)
    return paged([])
  })
}

beforeEach(async () => {
  testI18n = createInstance()
  await testI18n.init({
    lng: 'en',
    resources: { en: { translation: {} } },
    interpolation: { escapeValue: false },
  })
})

afterEach(() => {
  vi.restoreAllMocks()
})

describe('payment abnormality management', () => {
  it('lists limited users with their counts and lift time', async () => {
    mockLists({ users: [limitedUser] })
    render(<Fixture />)

    const row = (await screen.findByText('alice')).closest('tr')
    expect(row).not.toBeNull()
    const cells = within(row as HTMLElement)
    expect(cells.getByText('42')).toBeInTheDocument()
    expect(cells.getByText('Alice')).toBeInTheDocument()
    expect(cells.getByText('3')).toBeInTheDocument()
    expect(cells.getByText('Limited')).toBeInTheDocument()
  })

  it('shows the empty state when nobody is limited', async () => {
    mockLists({ users: [] })
    render(<Fixture />)

    expect(await screen.findByText('No limited users')).toBeInTheDocument()
    expect(await screen.findByText('No lift records yet')).toBeInTheDocument()
  })

  it('searches by the submitted keyword from the first page', async () => {
    const get = mockLists({ users: [limitedUser] })
    const user = userEvent.setup()
    render(<Fixture />)
    await screen.findByText('alice')

    await user.type(
      screen.getByRole('textbox', { name: 'Search by username or user ID' }),
      'ali'
    )
    await user.click(screen.getByRole('button', { name: 'Search' }))

    await waitFor(() =>
      expect(get).toHaveBeenCalledWith('/api/user/topup/pay-limits', {
        params: { keyword: 'ali', p: 1, page_size: 20 },
      })
    )
  })

  it('lifts a limit after confirmation with the note and refreshes the list', async () => {
    const state = { users: [limitedUser] }
    mockLists(state)
    const post = vi.spyOn(api, 'post').mockImplementation(async () => {
      state.users = [{ ...limitedUser, released: true }]
      return { data: { success: true, data: { id: 1 } } }
    })
    const user = userEvent.setup()
    render(<Fixture />)

    await user.click(
      await screen.findByRole('button', { name: 'Lift the limit for alice' })
    )
    const dialog = await screen.findByRole('alertdialog')
    await user.type(within(dialog).getByLabelText('Note'), 'called support')
    expect(post).not.toHaveBeenCalled()
    await user.click(within(dialog).getByRole('button', { name: 'Lift limit' }))

    expect(post).toHaveBeenCalledWith('/api/user/topup/pay-limits/release', {
      user_id: 42,
      note: 'called support',
    })
    expect(await screen.findByText('Lifted manually')).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Lift the limit for alice' })
    ).not.toBeInTheDocument()
  })

  it('rejects a window outside 1 to 1440 minutes before saving', async () => {
    mockLists({ users: [] })
    const put = vi.spyOn(api, 'put')
    const user = userEvent.setup()
    render(<Fixture />)

    const windowInput = screen.getByRole('spinbutton', {
      name: 'Window (minutes)',
    })
    await user.clear(windowInput)
    await user.type(windowInput, '0')
    await user.click(
      screen.getByRole('button', { name: 'Save order limit settings' })
    )

    expect(
      await screen.findByText('The window must be between 1 and 1440 minutes')
    ).toBeInTheDocument()
    expect(windowInput).toHaveAttribute('aria-invalid', 'true')
    expect(put).not.toHaveBeenCalled()
  })
})
