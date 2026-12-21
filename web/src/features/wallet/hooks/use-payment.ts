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
import i18next from 'i18next'
import { useState, useCallback, useEffect, useRef } from 'react'
import { toast } from 'sonner'

import { formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'

import {
  calculateAmount,
  calculateStripeAmount,
  calculateWaffoAmount,
  calculateWaffoPancakeAmount,
  requestPayment,
  requestStripePayment,
  isApiSuccess,
} from '../api'
import {
  isStripePayment,
  isWaffoPayment,
  isWaffoPancakePayment,
  submitPaymentForm,
} from '../lib'
import {
  EPAY_ORDER_LIMIT_MESSAGE_KEY,
  getEpayAmountServerError,
  type TranslatableMessage,
} from '../lib/epay-rules'
import type {
  AmountRequest,
  AmountResponse,
  EpayQRCodePaymentData,
} from '../types'

// ============================================================================
// Payment Hook
// ============================================================================

type AmountCalculator = (request: AmountRequest) => Promise<AmountResponse>

export interface PaymentAmountCalculators {
  regular: AmountCalculator
  stripe: AmountCalculator
  waffo: AmountCalculator
  waffoPancake: AmountCalculator
}

const defaultPaymentAmountCalculators: PaymentAmountCalculators = {
  regular: calculateAmount,
  stripe: calculateStripeAmount,
  waffo: calculateWaffoAmount,
  waffoPancake: calculateWaffoPancakeAmount,
}

// A number input fires change on every keystroke and mouse-wheel tick. Preview
// quotes share the per-IP global API bucket with the rest of the page, so an
// edit settles before it sends one quote request.
const AMOUNT_PREVIEW_DEBOUNCE_MS = 300

export interface PaymentQuote {
  /** Amount the user pays, including any fee */
  amount: number
  /** Payment fee included in amount, 0 when the merchant bears it */
  fee: number
}

export async function requestPaymentAmount(
  topupAmount: number,
  paymentType: string,
  calculators: PaymentAmountCalculators = defaultPaymentAmountCalculators
): Promise<PaymentQuote> {
  let calculator = calculators.regular
  if (isStripePayment(paymentType)) {
    calculator = calculators.stripe
  } else if (isWaffoPayment(paymentType)) {
    calculator = calculators.waffo
  } else if (isWaffoPancakePayment(paymentType)) {
    calculator = calculators.waffoPancake
  }

  const response = await calculator({ amount: topupAmount })
  if (!isApiSuccess(response) || !response.data) {
    return { amount: 0, fee: 0 }
  }

  const fee = Number.parseFloat(response.fee ?? '')
  return {
    amount: Number.parseFloat(response.data),
    fee: Number.isFinite(fee) && fee > 0 ? fee : 0,
  }
}

type ServerMessageFields = {
  message_key?: string
  message_params?: Record<string, unknown>
}

/**
 * Handle a rejected Epay checkout. Amount rejections are returned so the
 * form can show them next to the amount input instead of a toast; the order
 * frequency limit is a toast that also says when the limit lifts.
 */
export function handleEpayPaymentRejection(
  response: ServerMessageFields
): TranslatableMessage | null {
  const amountError = getEpayAmountServerError(response)
  if (amountError) {
    return amountError
  }
  if (response.message_key === EPAY_ORDER_LIMIT_MESSAGE_KEY) {
    const releaseAt = Number(response.message_params?.release_at)
    const parts = [i18next.t(EPAY_ORDER_LIMIT_MESSAGE_KEY)]
    if (Number.isFinite(releaseAt) && releaseAt > 0) {
      parts.push(
        i18next.t('The limit lifts automatically at {{time}}.', {
          time: formatTimestampToDate(releaseAt),
        })
      )
    }
    toast.error(parts.join(' '))
    return null
  }
  handleServerError(response, i18next.t('Payment request failed'))
  return null
}

export function usePayment() {
  const [amount, setAmount] = useState<number>(0)
  const [fee, setFee] = useState<number>(0)
  const [calculating, setCalculating] = useState(false)
  const [processing, setProcessing] = useState(false)
  const [wechatPayment, setWechatPayment] =
    useState<EpayQRCodePaymentData | null>(null)
  const [amountServerError, setAmountServerError] =
    useState<TranslatableMessage | null>(null)
  const clearAmountServerError = useCallback(
    () => setAmountServerError(null),
    []
  )
  const clearWechatPayment = useCallback(() => setWechatPayment(null), [])
  const restoreWechatPayment = useCallback(
    (payment: EpayQRCodePaymentData) => setWechatPayment(payment),
    []
  )
  const previewTimerRef = useRef<number | null>(null)
  const quoteRequestIdRef = useRef(0)

  const cancelScheduledAmountPreview = useCallback(() => {
    if (previewTimerRef.current !== null) {
      window.clearTimeout(previewTimerRef.current)
      previewTimerRef.current = null
    }
  }, [])

  useEffect(() => cancelScheduledAmountPreview, [cancelScheduledAmountPreview])

  // Calculate payment amount
  const calculatePaymentAmount = useCallback(
    async (topupAmount: number, paymentType: string) => {
      cancelScheduledAmountPreview()
      const requestId = ++quoteRequestIdRef.current
      try {
        setCalculating(true)
        const quote = await requestPaymentAmount(topupAmount, paymentType)
        if (requestId !== quoteRequestIdRef.current) {
          return quote.amount
        }
        setAmount(quote.amount)
        setFee(quote.fee)
        return quote.amount
      } catch {
        if (requestId === quoteRequestIdRef.current) {
          setAmount(0)
          setFee(0)
        }
        return 0
      } finally {
        if (requestId === quoteRequestIdRef.current) {
          setCalculating(false)
        }
      }
    },
    [cancelScheduledAmountPreview]
  )

  const scheduleCalculatePaymentAmount = useCallback(
    (topupAmount: number, paymentType: string) => {
      cancelScheduledAmountPreview()
      previewTimerRef.current = window.setTimeout(() => {
        previewTimerRef.current = null
        void calculatePaymentAmount(topupAmount, paymentType)
      }, AMOUNT_PREVIEW_DEBOUNCE_MS)
    },
    [calculatePaymentAmount, cancelScheduledAmountPreview]
  )

  // Process payment
  const processPayment = useCallback(
    async (topupAmount: number, paymentType: string) => {
      try {
        setProcessing(true)
        setWechatPayment(null)
        setAmountServerError(null)

        const isStripe = isStripePayment(paymentType)
        const amount = Math.floor(topupAmount)

        const response = isStripe
          ? await requestStripePayment({
              amount,
              payment_method: 'stripe',
            })
          : await requestPayment({
              amount,
              payment_method: paymentType,
            })

        if (!isApiSuccess(response)) {
          const errorData = response.data as Record<string, unknown> | undefined
          const tradeNo = errorData?.trade_no
          const expiresAt = errorData?.expires_at
          if (typeof tradeNo === 'string' && typeof expiresAt === 'number') {
            setWechatPayment({
              qrcode: '',
              trade_no: tradeNo,
              expires_at: expiresAt,
            })
            handleServerError(response, i18next.t('Payment request failed'))
            return true
          }
          setAmountServerError(
            handleEpayPaymentRejection(response as ServerMessageFields)
          )
          return false
        }

        // Handle Stripe payment
        if (isStripe && response.data?.pay_link) {
          window.open(response.data.pay_link as string, '_blank')
          toast.success(i18next.t('Redirecting to payment page...'))
          return true
        }

        // Handle non-Stripe payment
        if (!isStripe && response.data) {
          const paymentData = response.data as Record<string, unknown>
          const qrcode = paymentData.qrcode
          const tradeNo = paymentData.trade_no
          const expiresAt = paymentData.expires_at
          if (
            typeof qrcode === 'string' &&
            typeof tradeNo === 'string' &&
            typeof expiresAt === 'number'
          ) {
            setWechatPayment({
              ...(paymentData as Partial<EpayQRCodePaymentData>),
              qrcode,
              trade_no: tradeNo,
              expires_at: expiresAt,
            })
            toast.success(i18next.t('Payment initiated'))
            return true
          }

          const url = (response as unknown as { url?: string }).url
          if (url) {
            submitPaymentForm(url, response.data)
            toast.success(i18next.t('Redirecting to payment page...'))
            return true
          }
        }

        return false
      } catch (error) {
        handleServerError(error, i18next.t('Payment request failed'))
        return false
      } finally {
        setProcessing(false)
      }
    },
    []
  )

  return {
    amount,
    fee,
    calculating,
    processing,
    wechatPayment,
    calculatePaymentAmount,
    scheduleCalculatePaymentAmount,
    processPayment,
    clearWechatPayment,
    restoreWechatPayment,
    setAmount,
    amountServerError,
    clearAmountServerError,
  }
}
