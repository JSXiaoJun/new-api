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
import { RESTRICTED_EPAY_PAYMENT_TYPES } from '../constants'
import type { PaymentMethod, TopupInfo } from '../types'

// ============================================================================
// WeChat/Alipay Epay checkout rules
// ============================================================================

/** Server message keys the recharge form shows next to the amount input. */
export const EPAY_AMOUNT_MESSAGE_KEYS = {
  belowMin: 'Top-up amount cannot be less than {{min}}',
  notInteger: 'Amount must be a whole number',
  notMultiple:
    'Amount must be a multiple of {{min}}. Current {{input}}; enter {{lower}} or {{upper}}.',
} as const

/** Server message key for the WeChat/Alipay order frequency limit. */
export const EPAY_ORDER_LIMIT_MESSAGE_KEY =
  'Create orders too frequently. Please contact the administrator to lift the limit.'

/** A message to translate with t(key, params). */
export interface TranslatableMessage {
  key: string
  params?: Record<string, unknown>
}

export type EpayAmountIssue =
  | { kind: 'empty' }
  | { kind: 'ok' }
  | { kind: 'below_min'; min: number }
  | { kind: 'not_integer' }
  | {
      kind: 'not_multiple'
      base: number
      input: number
      lower: number
      upper: number
    }

/** Whether a payment method is one the WeChat/Alipay rules apply to. */
export function isRestrictedEpayMethod(method: Pick<PaymentMethod, 'type'>) {
  return RESTRICTED_EPAY_PAYMENT_TYPES.includes(method.type)
}

/** The multiple WeChat/Alipay amounts must follow, or 0 when the rule is off. */
export function getEpayAmountMultiple(topupInfo: TopupInfo | null): number {
  const rule = topupInfo?.epay_amount_multiple
  if (!rule?.enabled || !Number.isFinite(rule.base) || rule.base <= 0) {
    return 0
  }
  return rule.base
}

/**
 * Check the amount typed for a WeChat/Alipay Epay top-up, in the same order
 * as the server: below the minimum, then whole number, then multiple. An
 * empty or unparsable input has no issue to show.
 */
export function checkEpayTopupAmount(
  raw: string,
  minTopup: number,
  multiple: number
): EpayAmountIssue {
  const text = raw.trim()
  const value = Number(text)
  if (text === '' || !Number.isFinite(value)) {
    return { kind: 'empty' }
  }
  if (value < minTopup || value <= 0) {
    return { kind: 'below_min', min: minTopup }
  }
  if (!Number.isInteger(value)) {
    return { kind: 'not_integer' }
  }
  if (multiple > 0 && value % multiple !== 0) {
    const lower = Math.floor(value / multiple) * multiple
    return {
      kind: 'not_multiple',
      base: multiple,
      input: value,
      lower,
      upper: lower + multiple,
    }
  }
  return { kind: 'ok' }
}

/** The message for an amount issue, or null when there is nothing wrong. */
export function getEpayAmountIssueMessage(
  issue: EpayAmountIssue
): TranslatableMessage | null {
  switch (issue.kind) {
    case 'below_min':
      return {
        key: 'Minimum topup amount: {{amount}}',
        params: { amount: issue.min },
      }
    case 'not_integer':
      return { key: EPAY_AMOUNT_MESSAGE_KEYS.notInteger }
    case 'not_multiple':
      return {
        key: EPAY_AMOUNT_MESSAGE_KEYS.notMultiple,
        params: {
          min: issue.base,
          input: issue.input,
          lower: issue.lower,
          upper: issue.upper,
        },
      }
    default:
      return null
  }
}

/** Read a server rejection the amount field should show inline. */
export function getEpayAmountServerError(response: {
  message_key?: string
  message_params?: Record<string, unknown>
}): TranslatableMessage | null {
  const key = response.message_key
  if (!key) return null
  const keys: readonly string[] = Object.values(EPAY_AMOUNT_MESSAGE_KEYS)
  if (!keys.includes(key)) return null
  return { key, params: response.message_params }
}
