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
import userEvent from '@testing-library/user-event'
import { type ComponentProps, useState } from 'react'
import { describe, expect, it, vi } from 'vitest'

import type { TopupInfo } from '../../types'
import { RechargeFormCard } from '../recharge-form-card'

type CardProps = ComponentProps<typeof RechargeFormCard>

const multipleError =
  'Amount must be a multiple of 10. Current 15; enter 10 or 20.'
const multipleHint = 'Amount must be a multiple of 10'

function topupInfo(multipleEnabled: boolean): TopupInfo {
  return {
    enable_online_topup: true,
    enable_stripe_topup: true,
    enable_waffo_topup: true,
    min_topup: 10,
    stripe_min_topup: 1,
    epay_amount_multiple: { enabled: multipleEnabled, base: 10 },
    pay_methods: [
      { name: 'Alipay', type: 'alipay', min_topup: 0 },
      { name: 'WeChat', type: 'wxpay', min_topup: 0 },
      // A site-defined Epay method whose name mimics a restricted one.
      { name: 'U Wallet (WeChat)', type: 'custom1', min_topup: 0 },
      { name: 'Stripe', type: 'stripe', min_topup: 1 },
    ],
    amount_options: [],
    discount: {},
  } as TopupInfo
}

/** Holds the amount like the wallet page, so typing updates the card. */
function Harness(
  props: Partial<CardProps> & { multipleEnabled?: boolean; initial?: number }
) {
  const [amount, setAmount] = useState(props.initial ?? 10)
  return (
    <RechargeFormCard
      topupInfo={topupInfo(props.multipleEnabled ?? true)}
      presetAmounts={[]}
      selectedPreset={null}
      topupAmount={amount}
      onTopupAmountChange={setAmount}
      paymentAmount={amount}
      calculating={false}
      onPaymentMethodSelect={vi.fn()}
      paymentLoading={null}
      redemptionCode=''
      onRedemptionCodeChange={vi.fn()}
      onRedeem={vi.fn()}
      redeeming={false}
      enableWaffoTopup
      waffoMinTopup={1}
      waffoPayMethods={[{ name: 'Waffo Card', payMethodType: 'CARD' }]}
      onWaffoMethodSelect={vi.fn()}
      usdt={{
        selected: false,
        onSelect: vi.fn(),
        onExit: vi.fn(),
        panel: <div>usdt panel</div>,
      }}
      {...props}
      onSelectPreset={(preset) => {
        props.onSelectPreset?.(preset)
        setAmount(preset.value)
      }}
    />
  )
}

function amountInput() {
  return screen.getByLabelText('Custom Amount')
}

async function enterAmount(value: string) {
  const user = userEvent.setup()
  await user.clear(amountInput())
  if (value) await user.type(amountInput(), value)
  return user
}

function methodButton(name: RegExp) {
  return screen.getByRole('button', { name })
}

describe('RechargeFormCard WeChat/Alipay amount rule', () => {
  it('shows the multiple error after blur and disables only WeChat and Alipay', async () => {
    render(<Harness />)

    const user = await enterAmount('15')
    await user.tab()

    expect(screen.getByRole('alert')).toHaveTextContent(multipleError)
    expect(methodButton(/^Alipay/)).toBeDisabled()
    expect(methodButton(/^WeChat/)).toBeDisabled()
    expect(methodButton(/^WeChat/)).toHaveAccessibleName(
      `WeChat. ${multipleError}`
    )
    expect(methodButton(/^U Wallet/)).toBeEnabled()
    expect(methodButton(/^Stripe/)).toBeEnabled()
    expect(methodButton(/USDT/)).toBeEnabled()
    expect(methodButton(/^Waffo Card/)).toBeEnabled()
  })

  it('links the error to the input while it is shown', async () => {
    render(<Harness />)

    const user = await enterAmount('15')
    await user.tab()

    const input = amountInput()
    const alert = screen.getByRole('alert')
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(input.getAttribute('aria-describedby')?.split(' ')).toContain(
      alert.id
    )
    expect(input).toHaveAccessibleDescription(
      `${multipleHint} ${multipleError}`
    )
  })

  it('clears the error and keeps the hint when a multiple is entered', async () => {
    render(<Harness />)

    let user = await enterAmount('15')
    await user.tab()
    user = await enterAmount('20')

    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(screen.getByText(multipleHint)).toBeInTheDocument()
    expect(amountInput()).not.toHaveAttribute('aria-invalid')
    expect(methodButton(/^WeChat/)).toBeEnabled()
  })

  it('updates the suggestion while typing once the error is shown', async () => {
    render(<Harness />)

    const user = await enterAmount('15')
    await user.tab()
    await user.type(amountInput(), '5')

    expect(screen.getByRole('alert')).toHaveTextContent(
      'Amount must be a multiple of 10. Current 155; enter 150 or 160.'
    )
  })

  it('shows no red error while a first invalid value is still being typed', async () => {
    render(<Harness />)

    await enterAmount('15')

    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(screen.getByText(multipleHint)).toBeInTheDocument()
    expect(methodButton(/^WeChat/)).toBeDisabled()
  })

  it.each([
    ['10.5', 'Amount must be a whole number'],
    ['5', 'Minimum topup amount: 10'],
  ])('reports %s as "%s" after blur', async (value, message) => {
    render(<Harness />)

    const user = await enterAmount(value)
    await user.tab()

    expect(screen.getByRole('alert')).toHaveTextContent(message)
  })

  it('shows no error and no NaN suggestion for an empty input', async () => {
    render(<Harness />)

    const user = await enterAmount('')
    await user.tab()

    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(document.body).not.toHaveTextContent(/NaN|Infinity/)
  })

  it('has no hint and lets WeChat pay 15 when the rule is off', async () => {
    const onPaymentMethodSelect = vi.fn()
    render(
      <Harness
        multipleEnabled={false}
        onPaymentMethodSelect={onPaymentMethodSelect}
      />
    )

    const user = await enterAmount('15')
    await user.tab()
    await user.click(methodButton(/^WeChat/))

    expect(screen.queryByText(multipleHint)).not.toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(onPaymentMethodSelect).toHaveBeenCalledWith(
      expect.objectContaining({ type: 'wxpay' })
    )
  })

  it('flags an invalid preset in place without changing the amount', async () => {
    const onSelectPreset = vi.fn()
    render(
      <Harness
        presetAmounts={[{ value: 15 }, { value: 20 }]}
        onSelectPreset={onSelectPreset}
      />
    )
    const user = userEvent.setup()

    await user.click(screen.getByRole('button', { name: /^15/ }))

    expect(onSelectPreset).toHaveBeenCalledWith({ value: 15 })
    expect(amountInput()).toHaveValue(15)
    expect(screen.getByRole('alert')).toHaveTextContent(
      'Amount must be a multiple of 10. Current 15; enter 10 or 20.'
    )
  })

  it('shows a server rejection at the amount input with the same sentence', () => {
    render(
      <Harness
        initial={15}
        amountServerError={{
          key: 'Amount must be a multiple of {{min}}. Current {{input}}; enter {{lower}} or {{upper}}.',
          params: { min: 10, input: 15, lower: 10, upper: 20 },
        }}
      />
    )

    expect(screen.getByRole('alert')).toHaveTextContent(multipleError)
    expect(amountInput()).toHaveAttribute('aria-invalid', 'true')
  })

  it('tells a limited user when WeChat/Alipay orders open again', () => {
    render(
      <Harness
        orderLimit={{
          enabled: true,
          limited: true,
          window_minutes: 60,
          max_unpaid: 3,
          unpaid_count: 3,
          remaining: 0,
          release_at: 1_800_000_000,
        }}
      />
    )

    expect(
      screen.getByText(
        /Create orders too frequently\. Please contact the administrator to lift the limit\. The limit lifts automatically at /
      )
    ).toBeInTheDocument()
    expect(methodButton(/^U Wallet/)).toBeEnabled()
  })
})
