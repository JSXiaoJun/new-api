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
import { render, screen } from '@testing-library/react'
import type { ReactNode } from 'react'
import { describe, expect, it, vi } from 'vitest'

import { PaymentResultPage } from '../payment-result-page'

vi.mock('@tanstack/react-router', () => ({
  Link: (props: { to: string; children?: ReactNode }) => (
    <a href={props.to}>{props.children}</a>
  ),
}))

describe('PaymentResultPage', () => {
  it('reports success for a finished trade and offers the wallet', () => {
    render(<PaymentResultPage tradeStatus='TRADE_SUCCESS' />)

    expect(screen.getByText('Payment successful')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Go to wallet' })).toHaveAttribute(
      'href',
      '/wallet'
    )
  })

  it('stays neutral when the gateway returns another trade status', () => {
    render(<PaymentResultPage tradeStatus='WAIT_BUYER_PAY' />)

    expect(screen.getByText('Payment is being processed')).toBeInTheDocument()
    expect(screen.queryByText('Payment successful')).not.toBeInTheDocument()
  })

  it('stays neutral when the gateway returns no status at all', () => {
    render(<PaymentResultPage />)

    expect(screen.getByText('Payment is being processed')).toBeInTheDocument()
    expect(
      screen.getByRole('link', { name: 'Go to wallet' })
    ).toBeInTheDocument()
  })
})
