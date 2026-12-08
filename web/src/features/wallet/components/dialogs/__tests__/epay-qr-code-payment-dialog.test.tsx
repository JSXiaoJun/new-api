/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'

import {
  cancelTopupPayment,
  confirmTopupQRCode,
  getTopupPaymentStatus,
} from '../../../api'
import { EpayQRCodePaymentDialog } from '../epay-qr-code-payment-dialog'

vi.mock('../../../api', () => ({
  cancelTopupPayment: vi.fn(),
  confirmTopupQRCode: vi.fn(),
  getTopupPaymentStatus: vi.fn(),
  refreshTopupQRCode: vi.fn(),
  isApiSuccess: (response: { success?: boolean }) => response.success === true,
}))

describe('EpayQRCodePaymentDialog', () => {
  afterEach(() => {
    vi.clearAllMocks()
  })

  it('cancels the pending order before closing the dialog', async () => {
    vi.mocked(cancelTopupPayment).mockResolvedValue({
      success: true,
      data: { trade_no: 'WX-1', status: 'cancelled' },
    })
    vi.mocked(getTopupPaymentStatus).mockResolvedValue({
      success: true,
      data: { trade_no: 'WX-1', status: 'pending' },
    })
    const onOpenChange = vi.fn()
    const user = userEvent.setup()

    render(
      <EpayQRCodePaymentDialog
        open
        onOpenChange={onOpenChange}
        payment={{
          qrcode: 'https://pay.example/WX-1',
          trade_no: 'WX-1',
          expires_at: Math.floor(Date.now() / 1000) + 900,
        }}
      />
    )

    await user.click(screen.getByRole('button', { name: 'Cancel Payment' }))

    await waitFor(() => expect(cancelTopupPayment).toHaveBeenCalledWith('WX-1'))
    expect(onOpenChange).toHaveBeenCalledWith(false)
  })

  it('settles a paid order instead of cancelling when the callback is late', async () => {
    vi.mocked(getTopupPaymentStatus).mockResolvedValue({
      success: true,
      data: { trade_no: 'WX-2', status: 'success' },
    })
    vi.mocked(cancelTopupPayment).mockResolvedValue({
      success: true,
      data: { trade_no: 'WX-2', status: 'cancelled' },
    })
    const onOpenChange = vi.fn()
    const onPaid = vi.fn()
    const user = userEvent.setup()

    render(
      <EpayQRCodePaymentDialog
        open
        onOpenChange={onOpenChange}
        onPaid={onPaid}
        payment={{
          qrcode: 'https://pay.example/WX-2',
          trade_no: 'WX-2',
          expires_at: Math.floor(Date.now() / 1000) + 900,
        }}
      />
    )

    await user.click(screen.getByRole('button', { name: 'Cancel Payment' }))

    await waitFor(() => expect(onPaid).toHaveBeenCalledTimes(1))
    expect(cancelTopupPayment).not.toHaveBeenCalled()
    expect(onOpenChange).toHaveBeenCalledWith(false)
  })

  it('shows the remaining payment time for an active order', () => {
    render(
      <EpayQRCodePaymentDialog
        open
        onOpenChange={vi.fn()}
        payment={{
          qrcode: 'https://pay.example/WX-3',
          trade_no: 'WX-3',
          expires_at: Math.floor(Date.now() / 1000) + 899,
        }}
      />
    )

    expect(screen.getByText(/Order time remaining:/)).toBeInTheDocument()
  })

  it('shows the QR code countdown separately from the order time', () => {
    const now = Math.floor(Date.now() / 1000)
    render(
      <EpayQRCodePaymentDialog
        open
        onOpenChange={vi.fn()}
        payment={{
          qrcode: 'https://pay.example/WX-5',
          trade_no: 'WX-5',
          expires_at: now + 900,
          qrcode_ttl_seconds: 60,
          qrcode_expires_at: now + 45,
        }}
      />
    )

    expect(screen.getByText('QR code refreshes in 60s')).toBeInTheDocument()
    const timer = screen.getByRole('timer')
    expect(timer).toHaveAttribute('aria-live', 'off')
    expect(timer).toHaveAttribute('aria-label', 'QR code refreshes in 45s')
  })

  it('stops offering a QR code once the refresh limit is reached', () => {
    render(
      <EpayQRCodePaymentDialog
        open
        onOpenChange={vi.fn()}
        payment={{
          qrcode: 'https://pay.example/WX-6',
          trade_no: 'WX-6',
          expires_at: Math.floor(Date.now() / 1000) + 900,
          qrcode_ttl_seconds: 60,
          qrcode_refresh_limit_reached: true,
        }}
      />
    )

    expect(
      screen.getByText(
        'The QR code cannot be refreshed again. Cancel this order and start a new one.'
      )
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Refresh QR Code' })
    ).not.toBeInTheDocument()
  })

  it('keeps an order open when the status check fails before cancellation', async () => {
    vi.mocked(getTopupPaymentStatus).mockResolvedValue({ success: false })
    const onOpenChange = vi.fn()
    const user = userEvent.setup()

    render(
      <EpayQRCodePaymentDialog
        open
        onOpenChange={onOpenChange}
        payment={{
          qrcode: 'https://pay.example/WX-4',
          trade_no: 'WX-4',
          expires_at: Math.floor(Date.now() / 1000) + 900,
        }}
      />
    )

    await user.click(screen.getByRole('button', { name: 'Cancel Payment' }))

    await waitFor(() => expect(getTopupPaymentStatus).toHaveBeenCalled())
    expect(cancelTopupPayment).not.toHaveBeenCalled()
    expect(onOpenChange).not.toHaveBeenCalled()
  })

  it('approves a new phone with its eight-digit code', async () => {
    vi.mocked(confirmTopupQRCode).mockResolvedValue({
      success: true,
      data: { state: 'redirect' },
    })
    const user = userEvent.setup()

    render(
      <EpayQRCodePaymentDialog
        open
        onOpenChange={vi.fn()}
        payment={{
          qrcode: 'https://pay.example/WX-7',
          trade_no: 'WX-7',
          expires_at: Math.floor(Date.now() / 1000) + 900,
        }}
      />
    )

    await user.click(
      screen.getByRole('button', {
        name: 'A new phone is scanning? Enter its code',
      })
    )
    await user.type(
      screen.getByLabelText('8-digit confirmation code'),
      '12345678'
    )
    await user.click(screen.getByRole('button', { name: 'Confirm phone' }))

    await waitFor(() =>
      expect(confirmTopupQRCode).toHaveBeenCalledWith('WX-7', '12345678')
    )
  })
})
