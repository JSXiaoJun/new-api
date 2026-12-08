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
// ============================================================================
// Wallet Type Definitions
// ============================================================================

/**
 * Generic API response
 */
export interface ApiResponse<T = unknown> {
  success?: boolean
  message?: string
  data?: T
}

/**
 * Standard API response types
 */
export type TopupInfoResponse = ApiResponse<TopupInfo>
export type RedemptionResponse = ApiResponse<number>
export type AmountResponse = ApiResponse<string> & {
  /** Payment fee included in data, sent by the Epay amount endpoint */
  fee?: string
}
export interface EpayQRCodePaymentData {
  qrcode: string
  trade_no: string
  expires_at: number
  payment_method?: string
  /** When the current entry code stops working (unix seconds) */
  qrcode_expires_at?: number
  /** Seconds left on the current entry code */
  qrcode_refresh_in?: number
  /** How many codes were issued for this order */
  qrcode_refreshed_count?: number
  /** Entry code lifetime in seconds */
  qrcode_ttl_seconds?: number
  qrcode_auto_refresh?: boolean
  /** The server has no live code; call the refresh endpoint */
  qrcode_needs_refresh?: boolean
  qrcode_refresh_limit_reached?: boolean
}

/** One unpaid QR order shown on the wallet card */
export interface PendingQRTopUp {
  trade_no: string
  payment_method: string
  money: number
  qrcode: string
  expires_at: number
  qrcode_expires_at?: number
  qrcode_refresh_in?: number
  qrcode_refreshed_count?: number
  qrcode_ttl_seconds?: number
  /** Server setting: rotate the code without asking the user */
  qrcode_auto_refresh?: boolean
  /** No more codes can be issued; the user has to order again */
  qrcode_refresh_limit_reached?: boolean
  state?: 'active' | 'refresh_needed' | 'refresh_limit_reached'
}
export type PaymentResponse = ApiResponse<
  Record<string, unknown> & Partial<EpayQRCodePaymentData>
> & {
  url?: string
}
export interface TopupPaymentStatus {
  trade_no: string
  status: TopupStatus
  complete_time?: number
  expires_at?: number
}
/** The user's standing against the WeChat/Alipay order frequency limit */
export interface EpayOrderLimitStatus {
  enabled: boolean
  limited: boolean
  window_minutes: number
  max_unpaid: number
  unpaid_count: number
  remaining: number
  /** Unix seconds when the limit lifts, 0 when not limited */
  release_at: number
}
export type StripePaymentResponse = ApiResponse<{ pay_link: string }>
export type AffiliateCodeResponse = ApiResponse<string>
export type AffiliateTransferResponse = ApiResponse
export type CreemPaymentResponse = ApiResponse<{ checkout_url: string }>
export type WaffoPaymentResponse = ApiResponse<
  { payment_url?: string } | string
>
export type WaffoPancakePaymentResponse = ApiResponse<
  | {
      checkout_url?: string
      session_id?: string
      expires_at?: number | string
      order_id?: string
      // Self-service session token + expiry — surfaced by the backend so
      // future flows (refund / cancel from new-api's own UI) can use them
      // without re-issuing checkout. Not consumed by the current handler.
      token?: string
      token_expires_at?: number | string
    }
  | string
>

/**
 * Creem product configuration
 */
export interface CreemProduct {
  /** Product display name */
  name: string
  /** Creem product ID */
  productId: string
  /** Product price */
  price: number
  /** Quota amount to credit */
  quota: number
  /** Currency (USD or EUR) */
  currency: 'USD' | 'EUR'
}

/**
 * Creem payment request
 */
export interface CreemPaymentRequest {
  /** Creem product ID */
  product_id: string
  /** Payment method identifier */
  payment_method: 'creem'
}

/**
 * Payment method configuration
 */
export interface PaymentMethod {
  /** Display name of payment method */
  name: string
  /** Payment method type identifier */
  type: string
  /** Legacy optional color for UI display */
  color?: string
  /** Minimum topup amount for this payment method */
  min_topup?: number
  /** Optional react-icons component name or safe icon URL */
  icon?: string
}

/**
 * Waffo payment method configuration
 */
export interface WaffoPayMethod {
  /** Display name of payment method */
  name: string
  /** Optional icon path */
  icon?: string
  /** Waffo pay method type */
  payMethodType?: string
  /** Waffo pay method name */
  payMethodName?: string
}

/**
 * Topup configuration information
 */
export interface TopupInfo {
  /** Whether online topup is enabled */
  enable_online_topup: boolean
  /** Whether Stripe topup is enabled */
  enable_stripe_topup: boolean
  /** Available payment methods */
  pay_methods: PaymentMethod[]
  /** Minimum topup amount for online topup */
  min_topup: number
  /** Minimum topup amount for Stripe */
  stripe_min_topup: number
  /** Preset amount options */
  amount_options: number[]
  /** Discount rates by amount */
  discount: Record<number, number>
  /** Bonus percentage by minimum top-up amount */
  bonus?: Record<number, number>
  /**
   * WeChat/Alipay Epay amounts must be a multiple of base (in the unit of the
   * amount input) while enabled
   */
  epay_amount_multiple?: { enabled: boolean; base: number }
  /** Epay fee the user pays on orders below the threshold (CNY, percent) */
  epay_fee?: { enabled: boolean; threshold: number; rate: number }
  /** Optional topup link for purchasing codes */
  topup_link?: string
  /** Whether Creem topup is enabled */
  enable_creem_topup?: boolean
  /** Available Creem products */
  creem_products?: CreemProduct[]
  /** Whether Waffo topup is enabled */
  enable_waffo_topup?: boolean
  /** Available Waffo payment methods */
  waffo_pay_methods?: WaffoPayMethod[]
  /** Minimum topup amount for Waffo */
  waffo_min_topup?: number
  /** Whether Waffo Pancake topup is enabled */
  enable_waffo_pancake_topup?: boolean
  /** Whether USDT deposits are enabled with at least one verified network */
  enable_usdt_topup?: boolean
  /** Minimum topup amount for Waffo Pancake */
  waffo_pancake_min_topup?: number
  /** Whether redemption code usage is enabled */
  enable_redemption?: boolean
  /** Whether compliance confirmation has been completed */
  payment_compliance_confirmed?: boolean
  /** Current compliance terms version */
  payment_compliance_terms_version?: string
}

/**
 * Preset amount option with optional discount
 */
export interface PresetAmount {
  /** Preset amount value */
  value: number
  /** Optional discount rate (0-1) */
  discount?: number
}

/**
 * Redemption code request
 */
export interface RedemptionRequest {
  /** Redemption code key */
  key: string
}

/**
 * Pre-purchase confirmation request
 */
export interface PurchaseAgreementRequest {
  confirm_not_mainland_citizen: boolean
  confirm_not_in_mainland: boolean
  confirm_no_invoice: boolean
  /** Confirmation phrase typed by the user */
  statement: string
}

/**
 * Payment request parameters
 */
export interface PaymentRequest {
  /** Topup amount */
  amount: number
  /** Payment method identifier */
  payment_method: string
}

/**
 * Waffo payment request parameters
 */
export interface WaffoPaymentRequest {
  /** Topup amount */
  amount: number
  /** Optional server-side Waffo payment method index */
  pay_method_index?: number
}

/**
 * Waffo Pancake payment request parameters
 */
export interface WaffoPancakePaymentRequest {
  /** Topup amount */
  amount: number
}

/**
 * Amount calculation request
 */
export interface AmountRequest {
  /** Topup amount to calculate */
  amount: number
}

/**
 * Affiliate quota transfer request
 */
export interface AffiliateTransferRequest {
  /** Quota amount to transfer */
  quota: number
}

/**
 * User wallet data
 */
export interface UserWalletData {
  /** User ID */
  id: number
  /** Username */
  username: string
  /** Current quota balance */
  quota: number
  /** Total used quota */
  used_quota: number
  /** Total request count */
  request_count: number
  /** Affiliate quota (pending rewards) */
  aff_quota: number
  /** Total affiliate quota earned (historical) */
  aff_history_quota: number
  /** Number of successful affiliate invites */
  aff_count: number
  /** User group */
  group: string
  /** Whether the user has completed at least one top-up */
  has_paid: boolean
  /** Unix seconds when the pre-purchase confirmation was signed; 0 if unsigned */
  purchase_agreement_at?: number
}

/**
 * Topup record status
 */
export type TopupStatus =
  | 'success'
  | 'pending'
  | 'expired'
  | 'failed'
  | 'cancelled'

/**
 * Topup billing record
 */
export interface TopupRecord {
  /** Record ID */
  id: number
  /** User ID */
  user_id: number
  /** Topup amount (quota) */
  amount: number
  /** Payment amount (actual money paid) */
  money: number
  /** Trade/order number */
  trade_no: string
  /** Payment method type */
  payment_method: string
  /** Payment provider (epay, stripe, ...) */
  payment_provider?: string
  /** Creation timestamp */
  create_time: number
  /** Completion timestamp */
  complete_time?: number
  /** Payment status */
  status: TopupStatus
}

/**
 * Billing history response
 */
export interface BillingHistoryResponse {
  items: TopupRecord[]
  total: number
}

/**
 * Complete order request (admin only)
 */
export interface CompleteOrderRequest {
  trade_no: string
}
