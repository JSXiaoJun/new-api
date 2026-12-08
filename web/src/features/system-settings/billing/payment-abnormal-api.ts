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
import { requireServerSuccess } from '@/lib/server-error-message'

// ============================================================================
// WeChat/Alipay Epay order limit administration
// ============================================================================

export interface EpayOrderLimitedUser {
  user_id: number
  username: string
  display_name: string
  unpaid_count: number
  last_order_at: number
  release_at: number
  released: boolean
  last_released_at: number
}

export interface TopUpLimitRelease {
  id: number
  user_id: number
  username: string
  operator_id: number
  operator_username: string
  released_at: number
  order_count_at_release: number
  note: string
}

export interface PagedItems<T> {
  items: T[]
  total: number
  page: number
  page_size: number
}

interface ApiEnvelope<T> {
  success: boolean
  message?: string
  data?: T
}

export const PAY_LIMIT_QUERY_KEYS = {
  all: ['payment-abnormal'] as const,
  users: (keyword: string, page: number) =>
    ['payment-abnormal', 'users', keyword, page] as const,
  releases: (page: number) => ['payment-abnormal', 'releases', page] as const,
}

export async function listEpayOrderLimitedUsers(
  keyword: string,
  page: number,
  pageSize: number
): Promise<PagedItems<EpayOrderLimitedUser>> {
  const res = await api.get<ApiEnvelope<PagedItems<EpayOrderLimitedUser>>>(
    '/api/user/topup/pay-limits',
    { params: { keyword, p: page, page_size: pageSize } }
  )
  return requireServerSuccess(res.data).data as PagedItems<EpayOrderLimitedUser>
}

export async function releaseEpayOrderLimit(userId: number, note: string) {
  const res = await api.post<ApiEnvelope<TopUpLimitRelease>>(
    '/api/user/topup/pay-limits/release',
    { user_id: userId, note }
  )
  return requireServerSuccess(res.data).data
}

export async function listTopUpLimitReleases(
  page: number,
  pageSize: number
): Promise<PagedItems<TopUpLimitRelease>> {
  const res = await api.get<ApiEnvelope<PagedItems<TopUpLimitRelease>>>(
    '/api/user/topup/pay-limits/releases',
    { params: { p: page, page_size: pageSize } }
  )
  return requireServerSuccess(res.data).data as PagedItems<TopUpLimitRelease>
}

// ============================================================================
// Payer-abuse bans (one account funded by too many payer accounts)
// ============================================================================

export interface EpayPayerBannedUser {
  user_id: number
  username: string
  display_name: string
  banned_at: number
  payment_method: string
  payer_count: number
  last_paid_at: number
  previous_status: number
}

export interface EpayPayerBanLift {
  id: number
  user_id: number
  username: string
  operator_id: number
  operator_username: string
  banned_at: number
  lifted_at: number
  payment_method: string
  payer_count: number
  note: string
}

export const PAYER_BAN_QUERY_KEYS = {
  all: ['payment-payer-ban'] as const,
  users: (keyword: string, page: number) =>
    ['payment-payer-ban', 'users', keyword, page] as const,
  lifts: (page: number) => ['payment-payer-ban', 'lifts', page] as const,
}

export async function listEpayPayerBannedUsers(
  keyword: string,
  page: number,
  pageSize: number
): Promise<PagedItems<EpayPayerBannedUser>> {
  const res = await api.get<ApiEnvelope<PagedItems<EpayPayerBannedUser>>>(
    '/api/user/topup/payer-bans',
    { params: { keyword, p: page, page_size: pageSize } }
  )
  return requireServerSuccess(res.data).data as PagedItems<EpayPayerBannedUser>
}

export async function liftEpayPayerBan(userId: number, note: string) {
  const res = await api.post<ApiEnvelope<unknown>>(
    '/api/user/topup/payer-bans/lift',
    { user_id: userId, note }
  )
  return requireServerSuccess(res.data).data
}

export async function listEpayPayerBanLifts(
  page: number,
  pageSize: number
): Promise<PagedItems<EpayPayerBanLift>> {
  const res = await api.get<ApiEnvelope<PagedItems<EpayPayerBanLift>>>(
    '/api/user/topup/payer-bans/lifts',
    { params: { p: page, page_size: pageSize } }
  )
  return requireServerSuccess(res.data).data as PagedItems<EpayPayerBanLift>
}
