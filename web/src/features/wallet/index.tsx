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
import { useQuery } from '@tanstack/react-query'
import { useState, useEffect, useCallback, useMemo, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { SectionPageLayout } from '@/components/layout'
import { UsdtDepositPanel } from '@/features/usdt-deposit/components/usdt-deposit-panel'
import { useStatus } from '@/hooks/use-status'
import { useSystemConfig } from '@/hooks/use-system-config'
import { getSelf } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import {
  cancelTopupPayment,
  getEpayOrderLimitStatus,
  getPendingQRTopUp,
  isApiSuccess,
  refreshTopupQRCode,
} from './api'
import { AffiliateRewardsCard } from './components/affiliate-rewards-card'
import { BillingHistoryDialog } from './components/dialogs/billing-history-dialog'
import { CreemConfirmDialog } from './components/dialogs/creem-confirm-dialog'
import { EpayQRCodePaymentDialog } from './components/dialogs/epay-qr-code-payment-dialog'
import { PaymentConfirmDialog } from './components/dialogs/payment-confirm-dialog'
import { PurchaseAgreementDialog } from './components/dialogs/purchase-agreement-dialog'
import { TransferDialog } from './components/dialogs/transfer-dialog'
import { RechargeFormCard } from './components/recharge-form-card'
import { SubscriptionPlansCard } from './components/subscription-plans-card'
import { WalletStatsCard } from './components/wallet-stats-card'
import { DEFAULT_DISCOUNT_RATE, PAYMENT_TYPES } from './constants'
import {
  useTopupInfo,
  usePayment,
  useAffiliate,
  useRedemption,
  useCreemPayment,
  useWaffoPayment,
  useWaffoPancakePayment,
} from './hooks'
import {
  getDefaultPaymentType,
  getMinTopupAmount,
  dispatchSelectedPayment,
} from './lib'
import { isRestrictedEpayMethod } from './lib/epay-rules'
import type {
  UserWalletData,
  PaymentMethod,
  PresetAmount,
  CreemProduct,
  WaffoPayMethod,
  EpayQRCodePaymentData,
  PendingQRTopUp,
} from './types'

interface WalletProps {
  initialShowHistory?: boolean
}

export function Wallet(props: WalletProps) {
  const { t } = useTranslation()
  const [user, setUser] = useState<UserWalletData | null>(null)
  const [userLoading, setUserLoading] = useState(true)
  const [topupAmount, setTopupAmount] = useState(0)
  const [selectedPreset, setSelectedPreset] = useState<number | null>(null)
  const [selectedPaymentMethod, setSelectedPaymentMethod] =
    useState<PaymentMethod>()
  const [selectedWaffoMethodIndex, setSelectedWaffoMethodIndex] = useState<
    number | null
  >(null)
  const [paymentLoading, setPaymentLoading] = useState<string | null>(null)
  const [confirmDialogOpen, setConfirmDialogOpen] = useState(false)
  const [transferDialogOpen, setTransferDialogOpen] = useState(false)
  const [billingDialogOpen, setBillingDialogOpen] = useState(false)
  const [redemptionCode, setRedemptionCode] = useState('')
  const [creemDialogOpen, setCreemDialogOpen] = useState(false)
  const [selectedCreemProduct, setSelectedCreemProduct] =
    useState<CreemProduct | null>(null)
  const [showSubscriptionPanel, setShowSubscriptionPanel] = useState(true)
  const [agreementDialogOpen, setAgreementDialogOpen] = useState(false)
  const [usdtSelected, setUsdtSelected] = useState(false)

  const { status } = useStatus()
  const { currency } = useSystemConfig()
  const { topupInfo, presetAmounts, loading: topupLoading } = useTopupInfo()

  // Only sites offering WeChat or Alipay through Epay have an order limit.
  const hasRestrictedEpayMethods =
    topupInfo?.enable_online_topup === true &&
    topupInfo.pay_methods.some(isRestrictedEpayMethod)
  const orderLimitQuery = useQuery({
    queryKey: ['wallet', 'epay-order-limit'],
    queryFn: async () => {
      const response = await getEpayOrderLimitStatus()
      return isApiSuccess(response) && response.data ? response.data : null
    },
    enabled: hasRestrictedEpayMethods,
    meta: { errorToast: false },
  })
  const refetchOrderLimit = orderLimitQuery.refetch

  // Calculate effective exchange rate - when display type is USD, use rate of 1
  const effectiveUsdExchangeRate = useMemo(() => {
    return currency?.quotaDisplayType === 'USD'
      ? 1
      : currency?.usdExchangeRate || 1
  }, [currency?.quotaDisplayType, currency?.usdExchangeRate])
  const {
    amount: paymentAmount,
    fee: paymentFee,
    calculating,
    processing,
    wechatPayment,
    calculatePaymentAmount,
    scheduleCalculatePaymentAmount,
    processPayment,
    clearWechatPayment,
    restoreWechatPayment,
    amountServerError,
    clearAmountServerError,
  } = usePayment()

  // An amount the server rejected is shown next to the amount input, so the
  // confirmation dialog closes to reveal it.
  useEffect(() => {
    if (amountServerError) {
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setConfirmDialogOpen(false)
    }
  }, [amountServerError])
  const {
    affiliateLink,
    loading: affiliateLoading,
    transferQuota,
    transferring,
  } = useAffiliate()
  const { redeeming, redeemCode } = useRedemption()
  const { processing: creemProcessing, processCreemPayment } = useCreemPayment()
  const { processing: waffoProcessing, processWaffoPayment } = useWaffoPayment()
  const { processing: pancakeProcessing, processWaffoPancakePayment } =
    useWaffoPancakePayment()

  // Fetch and refresh user data
  const fetchUser = useCallback(async () => {
    try {
      setUserLoading(true)
      const response = await getSelf()
      if (response.success && response.data) {
        const userData = response.data as UserWalletData
        setUser(userData)
        const auth = useAuthStore.getState().auth
        if (auth.user) {
          auth.setUser({ ...auth.user, has_paid: userData.has_paid })
        }
      }
    } catch (error) {
      // eslint-disable-next-line no-console
      console.error('Failed to fetch user data:', error)
    } finally {
      setUserLoading(false)
    }
  }, [])

  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect
    fetchUser()
  }, [fetchUser])

  // 未签署购前确认的用户首次进入钱包时自动弹窗（关闭后本次访问不再自动弹出）
  const purchaseAgreementAt = user?.purchase_agreement_at ?? 0
  const purchaseAgreementSigned = purchaseAgreementAt > 0
  const agreementPromptedRef = useRef(false)
  useEffect(() => {
    if (!user || agreementPromptedRef.current) return
    agreementPromptedRef.current = true
    if (!purchaseAgreementSigned) {
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setAgreementDialogOpen(true)
    }
  }, [user, purchaseAgreementSigned])

  // 充值、兑换、订阅前的统一拦截：未签署则弹出购前确认
  const ensurePurchaseAgreement = useCallback(() => {
    if (purchaseAgreementSigned) return true
    setAgreementDialogOpen(true)
    return false
  }, [purchaseAgreementSigned])

  const handlePurchaseAgreementConfirmed = (signedAt: number) => {
    setUser((prev) =>
      prev ? { ...prev, purchase_agreement_at: signedAt } : prev
    )
    setAgreementDialogOpen(false)
  }

  // An unpaid order is surfaced on the add-funds card, not popped open: the
  // user may have closed the dialog on purpose.
  const [pendingQR, setPendingQR] = useState<PendingQRTopUp | null>(null)
  const refreshPendingQR = useCallback(async () => {
    try {
      const response = await getPendingQRTopUp()
      setPendingQR(
        isApiSuccess(response) && response.data ? response.data : null
      )
    } catch {
      // The card simply shows no pending order; ordering still works.
    }
  }, [])
  useEffect(() => {
    void refreshPendingQR()
  }, [refreshPendingQR])

  const openPendingPayment = useCallback(async () => {
    if (!pendingQR) return
    let payment: EpayQRCodePaymentData = {
      qrcode: pendingQR.qrcode,
      trade_no: pendingQR.trade_no,
      expires_at: pendingQR.expires_at,
      payment_method: pendingQR.payment_method,
      qrcode_expires_at: pendingQR.qrcode_expires_at,
      qrcode_ttl_seconds: pendingQR.qrcode_ttl_seconds,
      qrcode_refreshed_count: pendingQR.qrcode_refreshed_count,
      qrcode_auto_refresh: pendingQR.qrcode_auto_refresh,
      qrcode_refresh_limit_reached: pendingQR.qrcode_refresh_limit_reached,
    }
    // Payloads without a state come from sites that do not wrap QR codes; they
    // already carry the gateway code, so there is nothing to refresh.
    if (pendingQR.state !== undefined && pendingQR.state !== 'active') {
      const refreshed = await refreshTopupQRCode(pendingQR.trade_no)
      if (isApiSuccess(refreshed) && refreshed.data) {
        payment = refreshed.data
      } else {
        toast.error(refreshed.message || t('Failed to refresh the QR code'))
        return
      }
    }
    restoreWechatPayment(payment)
  }, [pendingQR, restoreWechatPayment, t])

  const cancelPendingPayment = useCallback(async () => {
    if (!pendingQR) return
    const response = await cancelTopupPayment(pendingQR.trade_no)
    if (!isApiSuccess(response)) {
      toast.error(response.message || t('Failed to cancel payment'))
      return
    }
    setPendingQR(null)
  }, [pendingQR, t])

  useEffect(() => {
    if (props.initialShowHistory) {
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setBillingDialogOpen(true)
      window.history.replaceState({}, '', window.location.pathname)
    }
  }, [props.initialShowHistory])

  // Initialize topup amount when topup info is loaded
  const topupAmountInitializedRef = useRef(false)
  useEffect(() => {
    if (topupInfo && !topupAmountInitializedRef.current) {
      topupAmountInitializedRef.current = true
      const minTopup = getMinTopupAmount(topupInfo)
      setTopupAmount(minTopup)

      // Calculate initial payment amount with default payment type
      const defaultPaymentType = getDefaultPaymentType(topupInfo)
      calculatePaymentAmount(minTopup, defaultPaymentType)
    }
  }, [topupInfo, calculatePaymentAmount])

  // Get current payment type (selected or default)
  const getCurrentPaymentType = useCallback(() => {
    return selectedPaymentMethod?.type || getDefaultPaymentType(topupInfo)
  }, [selectedPaymentMethod, topupInfo])

  // Handle preset selection
  const handleSelectPreset = (preset: PresetAmount) => {
    clearAmountServerError()
    setTopupAmount(preset.value)
    setSelectedPreset(preset.value)
    calculatePaymentAmount(preset.value, getCurrentPaymentType())
  }

  // Handle topup amount change. The amount itself updates immediately; the
  // server quote waits for the edit to settle so typing or scrolling the number
  // input cannot exhaust the shared API rate limit.
  const handleTopupAmountChange = (amount: number) => {
    clearAmountServerError()
    setTopupAmount(amount)
    setSelectedPreset(null)
    scheduleCalculatePaymentAmount(amount, getCurrentPaymentType())
  }

  // Handle payment method selection
  const handlePaymentMethodSelect = async (method: PaymentMethod) => {
    if (!ensurePurchaseAgreement()) return
    setSelectedPaymentMethod(method)
    setSelectedWaffoMethodIndex(null)
    setPaymentLoading(method.type)

    try {
      // Validate minimum topup
      const minTopup = getMinTopupAmount(topupInfo)
      if (topupAmount < minTopup) {
        return
      }

      // Calculate payment amount and show confirmation dialog
      await calculatePaymentAmount(topupAmount, method.type)
      setConfirmDialogOpen(true)
    } finally {
      setPaymentLoading(null)
    }
  }

  // Handle payment confirmation
  const handlePaymentConfirm = async () => {
    if (!selectedPaymentMethod) return

    const success = await dispatchSelectedPayment(
      selectedPaymentMethod,
      topupAmount,
      selectedWaffoMethodIndex,
      {
        regular: processPayment,
        waffo: processWaffoPayment,
        waffoPancake: processWaffoPancakePayment,
      }
    )

    if (success) {
      setConfirmDialogOpen(false)
      await fetchUser()
    }
    if (hasRestrictedEpayMethods) {
      void refetchOrderLimit()
    }
  }

  const handleWechatPaymentCompleted = useCallback(async () => {
    await fetchUser()
    await refreshPendingQR()
  }, [fetchUser, refreshPendingQR])

  // Handle redemption
  const handleRedeem = async () => {
    if (!ensurePurchaseAgreement()) return
    if (!redemptionCode) return

    const success = await redeemCode(redemptionCode)
    if (success) {
      setRedemptionCode('')
      await fetchUser()
    }
  }

  // Handle transfer
  const handleTransfer = async (amount: number) => {
    const success = await transferQuota(amount)
    if (success) {
      await fetchUser()
    }
    return success
  }

  // Handle Creem product selection
  const handleCreemProductSelect = (product: CreemProduct) => {
    if (!ensurePurchaseAgreement()) return
    setSelectedCreemProduct(product)
    setCreemDialogOpen(true)
  }

  // Handle Creem payment confirmation
  const handleCreemConfirm = async () => {
    if (!selectedCreemProduct) return

    const success = await processCreemPayment(selectedCreemProduct.productId)
    if (success) {
      setCreemDialogOpen(false)
      setSelectedCreemProduct(null)
      await fetchUser()
    }
  }

  const handleWaffoMethodSelect = async (
    method: WaffoPayMethod,
    index: number
  ) => {
    if (!ensurePurchaseAgreement()) return
    const loadingKey = `waffo-${index}`
    setSelectedPaymentMethod({
      name: method.name,
      type: PAYMENT_TYPES.WAFFO,
      icon: method.icon,
    })
    setSelectedWaffoMethodIndex(index)
    setPaymentLoading(loadingKey)

    try {
      await calculatePaymentAmount(topupAmount, PAYMENT_TYPES.WAFFO)
      setConfirmDialogOpen(true)
    } finally {
      setPaymentLoading(null)
    }
  }

  // Get discount rate for current topup amount
  const getDiscountRate = useCallback(() => {
    return topupInfo?.discount?.[topupAmount] || DEFAULT_DISCOUNT_RATE
  }, [topupInfo, topupAmount])

  const handleSubscriptionAvailabilityChange = useCallback(
    (available: boolean) => {
      setShowSubscriptionPanel(available)
    },
    []
  )

  return (
    <>
      <SectionPageLayout>
        <SectionPageLayout.Title>{t('Wallet')}</SectionPageLayout.Title>
        <SectionPageLayout.Content>
          <div className='mx-auto flex w-full max-w-7xl flex-col gap-4 sm:gap-5'>
            <WalletStatsCard user={user} loading={userLoading} />

            <div
              className={
                showSubscriptionPanel
                  ? 'grid gap-4 xl:grid-cols-[minmax(0,1.05fr)_minmax(360px,0.95fr)] xl:items-start'
                  : 'grid gap-4'
              }
            >
              <div id='wallet-add-funds' className='scroll-mt-4'>
                <RechargeFormCard
                  topupInfo={topupInfo}
                  presetAmounts={presetAmounts}
                  selectedPreset={selectedPreset}
                  onSelectPreset={handleSelectPreset}
                  topupAmount={topupAmount}
                  onTopupAmountChange={handleTopupAmountChange}
                  paymentAmount={paymentAmount}
                  paymentFee={paymentFee}
                  calculating={calculating}
                  onPaymentMethodSelect={handlePaymentMethodSelect}
                  paymentLoading={paymentLoading}
                  redemptionCode={redemptionCode}
                  onRedemptionCodeChange={setRedemptionCode}
                  onRedeem={handleRedeem}
                  redeeming={redeeming}
                  topupLink={topupInfo?.topup_link}
                  loading={topupLoading}
                  priceRatio={(status?.price as number) || 1}
                  usdExchangeRate={effectiveUsdExchangeRate}
                  onOpenBilling={() => setBillingDialogOpen(true)}
                  creemProducts={topupInfo?.creem_products}
                  enableCreemTopup={topupInfo?.enable_creem_topup}
                  onCreemProductSelect={handleCreemProductSelect}
                  enableWaffoTopup={topupInfo?.enable_waffo_topup}
                  waffoPayMethods={topupInfo?.waffo_pay_methods}
                  waffoMinTopup={topupInfo?.waffo_min_topup}
                  onWaffoMethodSelect={handleWaffoMethodSelect}
                  enableWaffoPancakeTopup={
                    topupInfo?.enable_waffo_pancake_topup
                  }
                  purchaseAgreementSigned={purchaseAgreementSigned}
                  onOpenPurchaseAgreement={() => setAgreementDialogOpen(true)}
                  amountServerError={amountServerError}
                  orderLimit={orderLimitQuery.data}
                  pendingPayments={pendingQR ? [pendingQR] : []}
                  onOpenPendingPayment={() => void openPendingPayment()}
                  onCancelPendingPayment={() => void cancelPendingPayment()}
                  usdt={
                    topupInfo?.enable_usdt_topup
                      ? {
                          selected: usdtSelected,
                          onSelect: () => setUsdtSelected(true),
                          onExit: () => setUsdtSelected(false),
                          panel: (
                            <UsdtDepositPanel
                              onBeforeAddress={ensurePurchaseAgreement}
                              onCredited={fetchUser}
                            />
                          ),
                        }
                      : undefined
                  }
                />
              </div>

              <SubscriptionPlansCard
                topupInfo={topupInfo}
                onAvailabilityChange={handleSubscriptionAvailabilityChange}
                userQuota={user?.quota}
                onPurchaseSuccess={fetchUser}
                onBeforePurchase={ensurePurchaseAgreement}
              />
            </div>

            <AffiliateRewardsCard
              user={user}
              affiliateLink={affiliateLink}
              onTransfer={() => setTransferDialogOpen(true)}
              complianceConfirmed={
                topupInfo?.payment_compliance_confirmed !== false
              }
              loading={affiliateLoading}
            />
          </div>
        </SectionPageLayout.Content>
      </SectionPageLayout>

      <PurchaseAgreementDialog
        open={agreementDialogOpen}
        onOpenChange={setAgreementDialogOpen}
        signedAt={purchaseAgreementAt}
        onConfirmed={handlePurchaseAgreementConfirmed}
      />

      <PaymentConfirmDialog
        open={confirmDialogOpen}
        onOpenChange={setConfirmDialogOpen}
        onConfirm={handlePaymentConfirm}
        topupAmount={topupAmount}
        paymentAmount={paymentAmount}
        paymentMethod={selectedPaymentMethod}
        calculating={calculating}
        processing={processing || waffoProcessing || pancakeProcessing}
        discountRate={getDiscountRate()}
        feeAmount={paymentFee}
        usdExchangeRate={effectiveUsdExchangeRate}
      />

      <EpayQRCodePaymentDialog
        open={wechatPayment !== null}
        onOpenChange={(open) => {
          if (!open) {
            clearWechatPayment()
            void refreshPendingQR()
          }
        }}
        payment={wechatPayment}
        onPaid={handleWechatPaymentCompleted}
        onRefreshed={restoreWechatPayment}
      />

      <TransferDialog
        open={transferDialogOpen}
        onOpenChange={setTransferDialogOpen}
        onConfirm={handleTransfer}
        availableQuota={user?.aff_quota ?? 0}
        transferring={transferring}
      />

      <BillingHistoryDialog
        open={billingDialogOpen}
        onOpenChange={setBillingDialogOpen}
      />

      <CreemConfirmDialog
        open={creemDialogOpen}
        onOpenChange={setCreemDialogOpen}
        onConfirm={handleCreemConfirm}
        product={selectedCreemProduct}
        processing={creemProcessing}
      />
    </>
  )
}
