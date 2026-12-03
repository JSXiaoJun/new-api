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
import {
  flexRender,
  getCoreRowModel,
  useReactTable,
} from '@tanstack/react-table'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import type { ClientDisconnectMode } from '../../lib/client-disconnect'
import { channelSchema } from '../../types'
import { useChannelsColumns } from '../channels-columns'
import { ChannelsProvider } from '../channels-provider'

const channel = channelSchema.parse({
  id: 11,
  name: 'bulk-disconnect',
  type: 1,
  key: '',
  status: 1,
  created_time: 0,
  test_time: 0,
  response_time: 0,
  balance_updated_time: 0,
})

function ClientDisconnectHeader(props: {
  canEdit: boolean
  applyToFiltered: (mode: ClientDisconnectMode) => void
}) {
  const table = useReactTable({
    data: [channel],
    columns: useChannelsColumns({
      enableSelection: false,
      clientDisconnectBulk: {
        canEdit: props.canEdit,
        applyToFiltered: props.applyToFiltered,
      },
    }),
    getCoreRowModel: getCoreRowModel(),
  })
  const header = table
    .getHeaderGroups()[0]
    ?.headers.find((item) => item.column.id === 'client_disconnect')
  if (!header) return null
  return <>{flexRender(header.column.columnDef.header, header.getContext())}</>
}

function renderHeader(props: {
  canEdit: boolean
  applyToFiltered: (mode: ClientDisconnectMode) => void
}) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <ChannelsProvider>
        <ClientDisconnectHeader {...props} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
}

test('the header sorts the list by the disconnect mode', async () => {
  const user = userEvent.setup()
  renderHeader({ canEdit: true, applyToFiltered: vi.fn() })

  await user.click(screen.getByRole('button', { name: /Client disconnect/ }))

  expect(screen.getByRole('menuitem', { name: 'Asc' })).toBeVisible()
  expect(screen.getByRole('menuitem', { name: 'Desc' })).toBeVisible()
})

test('the header menu applies one mode to every filtered channel after confirming', async () => {
  const user = userEvent.setup()
  const applyToFiltered = vi.fn()
  renderHeader({ canEdit: true, applyToFiltered })

  await user.click(
    screen.getByRole('button', {
      name: 'Set the disconnect mode for all filtered channels',
    })
  )
  await user.click(
    screen.getByRole('menuitem', {
      name: 'Like new-api for all filtered channels',
    })
  )
  expect(
    screen.getByText('Switch every filtered channel to Like new-api?')
  ).toBeVisible()

  await user.click(screen.getByRole('button', { name: 'Switch' }))

  expect(applyToFiltered).toHaveBeenCalledWith('newapi')
})

test('cancelling the header confirmation applies nothing', async () => {
  const user = userEvent.setup()
  const applyToFiltered = vi.fn()
  renderHeader({ canEdit: true, applyToFiltered })

  await user.click(
    screen.getByRole('button', {
      name: 'Set the disconnect mode for all filtered channels',
    })
  )
  await user.click(
    screen.getByRole('menuitem', {
      name: 'Read on for all filtered channels',
    })
  )
  await user.click(screen.getByRole('button', { name: 'Cancel' }))

  expect(applyToFiltered).not.toHaveBeenCalled()
})
