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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { channelSchema, type Channel } from '../../types'
import { ClientDisconnectCell } from '../channels-columns'
import { ChannelsProvider } from '../channels-provider'

const TRIGGER_NAME = 'Client disconnect mode'
const originalAuth = useAuthStore.getState().auth

let client: QueryClient

function channelWithSettings(settings: Record<string, unknown>): Channel {
  return channelSchema.parse({
    id: 9,
    name: 'disconnect-channel',
    type: 1,
    key: '',
    status: 1,
    created_time: 1,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    settings: JSON.stringify(settings),
  })
}

function renderCell(channel: Channel) {
  return render(
    <QueryClientProvider client={client}>
      <ChannelsProvider>
        <ClientDisconnectCell channel={channel} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
}

function mockGlobalSwitch(enabled: boolean) {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      message: '',
      data: [
        {
          key: 'abnormal_billing_setting.continue_after_cloudflare_truncation',
          value: String(enabled),
        },
      ],
    },
  })
}

beforeEach(() => {
  client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: { id: 1, username: 'root', role: ROLE.SUPER_ADMIN },
    },
  })
  vi.spyOn(api, 'put').mockResolvedValue({ data: { success: true } })
})

afterEach(() => {
  useAuthStore.setState({ auth: originalAuth })
  vi.restoreAllMocks()
})

test('a channel without its own mode shows the dimmed global mode', async () => {
  mockGlobalSwitch(true)
  renderCell(channelWithSettings({}))
  const trigger = screen.getByRole('button', { name: TRIGGER_NAME })
  await waitFor(() => expect(trigger).toHaveTextContent('Read on'))
  expect(trigger.closest('.opacity-60')).not.toBeNull()
})

test('a channel following a switched-off global reads as new-api', async () => {
  mockGlobalSwitch(false)
  renderCell(channelWithSettings({}))
  const trigger = screen.getByRole('button', { name: TRIGGER_NAME })
  await waitFor(() => expect(trigger).toHaveTextContent('Like new-api'))
})

test('an explicitly configured channel is not dimmed', () => {
  mockGlobalSwitch(false)
  renderCell(channelWithSettings({ client_disconnect_mode: 'continue' }))
  const trigger = screen.getByRole('button', { name: TRIGGER_NAME })
  expect(trigger).toHaveTextContent('Read on')
  expect(trigger.closest('.opacity-60')).toBeNull()
})

test('choosing an official mode asks first and saves it on confirm', async () => {
  mockGlobalSwitch(true)
  const user = userEvent.setup()
  renderCell(channelWithSettings({ client_disconnect_mode: 'continue' }))

  await user.click(screen.getByRole('button', { name: TRIGGER_NAME }))
  await user.click(screen.getByRole('menuitem', { name: 'Like Sub2API' }))
  expect(screen.getByText('Switch this channel to Like Sub2API?')).toBeVisible()

  await user.click(screen.getByRole('button', { name: 'Switch' }))

  await waitFor(() => expect(api.put).toHaveBeenCalledTimes(1))
  const [, body] = vi.mocked(api.put).mock.calls[0]
  expect(body).toEqual({
    id: 9,
    settings: JSON.stringify({ client_disconnect_mode: 'sub2api' }),
  })
})

test('choosing read-on saves without a confirmation', async () => {
  mockGlobalSwitch(true)
  const user = userEvent.setup()
  renderCell(channelWithSettings({ client_disconnect_mode: 'newapi' }))

  await user.click(screen.getByRole('button', { name: TRIGGER_NAME }))
  await user.click(screen.getByRole('menuitem', { name: 'Read on' }))

  await waitFor(() => expect(api.put).toHaveBeenCalledTimes(1))
  const [, body] = vi.mocked(api.put).mock.calls[0]
  expect(JSON.parse((body as { settings: string }).settings)).toEqual({
    client_disconnect_mode: 'continue',
  })
})

test('cancelling the confirmation saves nothing', async () => {
  mockGlobalSwitch(true)
  const user = userEvent.setup()
  renderCell(channelWithSettings({ client_disconnect_mode: 'continue' }))

  await user.click(screen.getByRole('button', { name: TRIGGER_NAME }))
  await user.click(screen.getByRole('menuitem', { name: 'Like new-api' }))
  await user.click(screen.getByRole('button', { name: 'Cancel' }))

  expect(api.put).not.toHaveBeenCalled()
})

test('a channel editor without the sensitive write permission cannot change it', () => {
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: { id: 2, username: 'channel-write', role: ROLE.ADMIN },
    },
  })
  mockGlobalSwitch(true)
  renderCell(channelWithSettings({ client_disconnect_mode: 'continue' }))
  expect(screen.getByRole('button', { name: TRIGGER_NAME })).toBeDisabled()
})
