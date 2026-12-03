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
import { toast } from 'sonner'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { channelSchema, type Channel } from '../../types'
import { ClientDisconnectCell } from '../channels-columns'
import { ChannelsProvider } from '../channels-provider'

const SWITCH_NAME = 'Keep reading after client disconnect'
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

test('a channel without its own value shows the dimmed global state', async () => {
  mockGlobalSwitch(true)
  renderCell(channelWithSettings({}))
  const toggle = screen.getByRole('switch', { name: SWITCH_NAME })
  expect(toggle).toBeChecked()
  expect(toggle.closest('.opacity-60')).not.toBeNull()
})

test('a channel that follows a switched-off global reads as off', async () => {
  mockGlobalSwitch(false)
  renderCell(channelWithSettings({}))
  const toggle = screen.getByRole('switch', { name: SWITCH_NAME })
  await waitFor(() => expect(toggle).not.toBeChecked())
})

test('an explicitly configured channel is not dimmed', () => {
  mockGlobalSwitch(false)
  renderCell(channelWithSettings({ continue_after_client_disconnect: true }))
  const toggle = screen.getByRole('switch', { name: SWITCH_NAME })
  expect(toggle).toBeChecked()
  expect(toggle.closest('.opacity-60')).toBeNull()
})

test('switching a following channel on saves an explicit value', async () => {
  mockGlobalSwitch(false)
  const success = vi.spyOn(toast, 'success')
  const user = userEvent.setup()
  renderCell(channelWithSettings({}))
  const toggle = screen.getByRole('switch', { name: SWITCH_NAME })

  await user.click(toggle)

  await waitFor(() => expect(api.put).toHaveBeenCalledTimes(1))
  const [, body] = vi.mocked(api.put).mock.calls[0]
  expect(body).toEqual({
    id: 9,
    settings: JSON.stringify({ continue_after_client_disconnect: true }),
  })
  expect(success).toHaveBeenCalled()
})

test('switching off asks first and saves the stop policy only on confirm', async () => {
  mockGlobalSwitch(true)
  const user = userEvent.setup()
  renderCell(channelWithSettings({ continue_after_client_disconnect: true }))

  await user.click(screen.getByRole('switch', { name: SWITCH_NAME }))
  expect(
    screen.getByText('Stop reading upstream after the client disconnects?')
  ).toBeVisible()
  expect(api.put).not.toHaveBeenCalled()

  await user.click(screen.getByRole('button', { name: 'Turn off' }))

  await waitFor(() => expect(api.put).toHaveBeenCalledTimes(1))
  const [, body] = vi.mocked(api.put).mock.calls[0]
  expect(JSON.parse((body as { settings: string }).settings)).toEqual({
    continue_after_client_disconnect: false,
  })
})

test('cancelling the confirmation keeps reading and saves nothing', async () => {
  mockGlobalSwitch(true)
  const user = userEvent.setup()
  renderCell(channelWithSettings({ continue_after_client_disconnect: true }))

  await user.click(screen.getByRole('switch', { name: SWITCH_NAME }))
  await user.click(screen.getByRole('button', { name: 'Cancel' }))

  expect(screen.getByRole('switch', { name: SWITCH_NAME })).toBeChecked()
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
  renderCell(channelWithSettings({ continue_after_client_disconnect: true }))
  expect(screen.getByRole('switch', { name: SWITCH_NAME })).toHaveAttribute(
    'aria-disabled',
    'true'
  )
})
