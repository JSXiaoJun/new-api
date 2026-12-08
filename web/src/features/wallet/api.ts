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
import { api } from '@/lib/api'

import type {
  RedemptionRequest,
  PaymentRequest,
  AmountRequest,
  AffiliateTransferRequest,
  ApiResponse,
  TopupInfoResponse,
  RedemptionResponse,
  AmountResponse,
  PaymentResponse,
  StripePaymentResponse,
  AffiliateCodeResponse,
  AffiliateTransferResponse,
  BillingHistoryResponse,
  CompleteOrderRequest,
  CreemPaymentRequest,
  CreemPaymentResponse,
  WaffoPaymentRequest,
  WaffoPaymentResponse,
  WaffoPancakePaymentRequest,
  WaffoPancakePaymentResponse,
  TopupPaymentStatus,
  EpayQRCodePaymentData,
  PendingQRTopUp,
  EpayOrderLimitStatus,
  PurchaseAgreementRequest,
} from './types'

// ============================================================================
// Wallet API Functions
// ============================================================================

/**
 * Check if API response is successful
 */
export function isApiSuccess(response: ApiResponse): boolean {
  return response.success === true || response.message === 'success'
}

/**
 * Get topup configuration info
 */
export async function getTopupInfo(): Promise<TopupInfoResponse> {
  const res = await api.get('/api/user/topup/info')
  return res.data
}

/**
 * Sign the one-time pre-purchase confirmation for the current user
 */
export async function confirmPurchaseAgreement(
  request: PurchaseAgreementRequest
): Promise<ApiResponse<{ purchase_agreement_at: number }>> {
  const res = await api.post('/api/user/purchase-agreement', request)
  return res.data
}

/**
 * Redeem a topup code
 */
export async function redeemTopupCode(
  request: RedemptionRequest
): Promise<RedemptionResponse> {
  const res = await api.post('/api/user/topup', request)
  return res.data
}

/**
 * Calculate payment amount for regular payment
 */
export async function calculateAmount(
  request: AmountRequest
): Promise<AmountResponse> {
  const res = await api.post('/api/user/amount', request, {
    skipBusinessError: true,
  } as Record<string, unknown>)
  return res.data
}

/**
 * Calculate payment amount for Stripe payment
 */
export async function calculateStripeAmount(
  request: AmountRequest
): Promise<AmountResponse> {
  const res = await api.post('/api/user/stripe/amount', request, {
    skipBusinessError: true,
  } as Record<string, unknown>)
  return res.data
}

/**
 * Calculate payment amount for Waffo payment
 */
export async function calculateWaffoAmount(
  request: AmountRequest
): Promise<AmountResponse> {
  const res = await api.post('/api/user/waffo/amount', request, {
    skipBusinessError: true,
  } as Record<string, unknown>)
  return res.data
}

/**
 * Request regular payment
 */
export async function requestPayment(
  request: PaymentRequest
): Promise<PaymentResponse> {
  const res = await api.post('/api/user/pay', request, {
    skipBusinessError: true,
  } as Record<string, unknown>)
  return {
    ...res.data,
    url: res.data.url || (res as unknown as { url?: string }).url,
  }
}

/**
 * Whether new WeChat/Alipay Epay orders are currently limited for the user.
 */
export async function getEpayOrderLimitStatus(): Promise<
  ApiResponse<EpayOrderLimitStatus>
> {
  const res = await api.get('/api/user/topup/limit-status', {
    skipBusinessError: true,
  } as Record<string, unknown>)
  return res.data
}

/**
 * Poll the status of the authenticated user's Epay order.
 */
export async function getTopupPaymentStatus(
  tradeNo: string
): Promise<ApiResponse<TopupPaymentStatus>> {
  const res = await api.get('/api/user/topup/status', {
    params: { trade_no: tradeNo },
    skipBusinessError: true,
  } as Record<string, unknown>)
  return res.data
}

/**
 * Restore the user's active WeChat Epay order after reopening the wallet.
 */
export async function getPendingWechatPayment(): Promise<
  ApiResponse<EpayQRCodePaymentData | null>
> {
  const res = await api.get('/api/user/topup/pending-wechat', {
    skipBusinessError: true,
  } as Record<string, unknown>)
  return res.data
}

/**
 * The user's unpaid QR order with a usable entry code (or a refresh hint).
 */
export async function getPendingQRTopUp(): Promise<
  ApiResponse<PendingQRTopUp | null>
> {
  const res = await api.get('/api/user/topup/pending-qr', {
    skipBusinessError: true,
  } as Record<string, unknown>)
  return res.data
}

/**
 * Rotate the order's entry code without contacting the payment gateway.
 */
export async function refreshTopupQRCode(
  tradeNo: string
): Promise<ApiResponse<EpayQRCodePaymentData>> {
  const res = await api.post(
    '/api/user/topup/qr/refresh',
    { trade_no: tradeNo },
    {
      skipBusinessError: true,
    } as Record<string, unknown>
  )
  return res.data
}

/**
 * Approve the phone that is waiting for the eight-digit confirmation code.
 */
export async function confirmTopupQRCode(
  tradeNo: string,
  code: string
): Promise<ApiResponse<{ state: string }>> {
  const res = await api.post(
    '/api/user/topup/qr/confirm',
    { trade_no: tradeNo, code },
    { skipBusinessError: true } as Record<string, unknown>
  )
  return res.data
}

/**
 * Cancel the authenticated user's pending WeChat payment.
 */
export async function cancelTopupPayment(
  tradeNo: string
): Promise<ApiResponse<{ trade_no: string; status: string }>> {
  const res = await api.post('/api/user/topup/cancel', { trade_no: tradeNo }, {
    skipBusinessError: true,
  } as Record<string, unknown>)
  return res.data
}

/**
 * Request Stripe payment
 */
export async function requestStripePayment(
  request: PaymentRequest
): Promise<StripePaymentResponse> {
  const res = await api.post('/api/user/stripe/pay', request, {
    skipBusinessError: true,
  } as Record<string, unknown>)
  return res.data
}

/**
 * Request Creem payment
 */
export async function requestCreemPayment(
  request: CreemPaymentRequest
): Promise<CreemPaymentResponse> {
  const res = await api.post('/api/user/creem/pay', request, {
    skipBusinessError: true,
  } as Record<string, unknown>)
  return res.data
}

/**
 * Request Waffo payment
 */
export async function requestWaffoPayment(
  request: WaffoPaymentRequest
): Promise<WaffoPaymentResponse> {
  const res = await api.post('/api/user/waffo/pay', request, {
    skipBusinessError: true,
  } as Record<string, unknown>)
  return res.data
}

/**
 * Calculate payment amount for Waffo Pancake payment
 */
export async function calculateWaffoPancakeAmount(
  request: AmountRequest
): Promise<AmountResponse> {
  const res = await api.post('/api/user/waffo-pancake/amount', request, {
    skipBusinessError: true,
  } as Record<string, unknown>)
  return res.data
}

/**
 * Request Waffo Pancake payment
 */
export async function requestWaffoPancakePayment(
  request: WaffoPancakePaymentRequest
): Promise<WaffoPancakePaymentResponse> {
  const res = await api.post('/api/user/waffo-pancake/pay', request, {
    skipBusinessError: true,
  } as Record<string, unknown>)
  return res.data
}

/**
 * Get affiliate code
 */
export async function getAffiliateCode(): Promise<AffiliateCodeResponse> {
  const res = await api.get('/api/user/aff')
  return res.data
}

/**
 * Transfer affiliate quota to balance
 */
export async function transferAffiliateQuota(
  request: AffiliateTransferRequest
): Promise<AffiliateTransferResponse> {
  const res = await api.post('/api/user/aff_transfer', request)
  return res.data
}

/**
 * Get billing history for current user
 */
export async function getUserBillingHistory(
  page: number,
  pageSize: number,
  keyword?: string
): Promise<ApiResponse<BillingHistoryResponse>> {
  const params = new URLSearchParams({
    p: page.toString(),
    page_size: pageSize.toString(),
  })
  if (keyword) {
    params.append('keyword', keyword)
  }
  const res = await api.get(`/api/user/topup/self?${params.toString()}`)
  return res.data
}

/**
 * Get billing history for all users (admin only)
 */
export async function getAllBillingHistory(
  page: number,
  pageSize: number,
  keyword?: string
): Promise<ApiResponse<BillingHistoryResponse>> {
  const params = new URLSearchParams({
    p: page.toString(),
    page_size: pageSize.toString(),
  })
  if (keyword) {
    params.append('keyword', keyword)
  }
  const res = await api.get(`/api/user/topup?${params.toString()}`)
  return res.data
}

/**
 * Complete a pending order (admin only)
 */
export async function completeOrder(
  request: CompleteOrderRequest
): Promise<ApiResponse> {
  const res = await api.post('/api/user/topup/complete', request)
  return res.data
}
