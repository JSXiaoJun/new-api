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
import {
  Coins,
  Gift,
  ExternalLink,
  Loader2,
  Receipt,
  ShieldAlert,
  ShieldCheck,
  WalletCards,
} from 'lucide-react'
import { type ReactNode, useId, useState, useEffect } from 'react'
import { Trans, useTranslation } from 'react-i18next'

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader } from '@/components/ui/card'
import { FieldError } from '@/components/ui/field'
import { IconBadge } from '@/components/ui/icon-badge'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Skeleton } from '@/components/ui/skeleton'
import { TitledCard } from '@/components/ui/titled-card'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import {
  formatCurrency,
  getDiscountLabel,
  getPaymentIcon,
  getMinTopupAmount,
  getTopUpBonusPercent,
  calculatePresetPricing,
} from '../lib'
import {
  checkEpayTopupAmount,
  EPAY_ORDER_LIMIT_MESSAGE_KEY,
  getEpayAmountIssueMessage,
  getEpayAmountMultiple,
  isRestrictedEpayMethod,
  type TranslatableMessage,
} from '../lib/epay-rules'
import type {
  EpayOrderLimitStatus,
  PaymentMethod,
  PresetAmount,
  TopupInfo,
  CreemProduct,
  WaffoPayMethod,
  PendingQRTopUp,
} from '../types'
import { CreemProductsSection } from './creem-products-section'

/** USDT deposits as a payment method that swaps the amount form for a panel. */
export interface UsdtTopupOption {
  selected: boolean
  onSelect: () => void
  onExit: () => void
  panel: ReactNode
}

interface RechargeFormCardProps {
  topupInfo: TopupInfo | null
  presetAmounts: PresetAmount[]
  selectedPreset: number | null
  onSelectPreset: (preset: PresetAmount) => void
  topupAmount: number
  onTopupAmountChange: (amount: number) => void
  paymentAmount: number
  /** Payment fee included in paymentAmount */
  paymentFee?: number
  calculating: boolean
  onPaymentMethodSelect: (method: PaymentMethod) => void
  paymentLoading: string | null
  redemptionCode: string
  onRedemptionCodeChange: (code: string) => void
  onRedeem: () => void
  redeeming: boolean
  topupLink?: string
  loading?: boolean
  priceRatio?: number
  usdExchangeRate?: number
  onOpenBilling?: () => void
  creemProducts?: CreemProduct[]
  enableCreemTopup?: boolean
  onCreemProductSelect?: (product: CreemProduct) => void
  enableWaffoTopup?: boolean
  waffoPayMethods?: WaffoPayMethod[]
  waffoMinTopup?: number
  onWaffoMethodSelect?: (method: WaffoPayMethod, index: number) => void
  enableWaffoPancakeTopup?: boolean
  purchaseAgreementSigned?: boolean
  onOpenPurchaseAgreement?: () => void
  usdt?: UsdtTopupOption
  /** WeChat/Alipay amount rejection from the server, shown at the amount */
  amountServerError?: TranslatableMessage | null
  /** WeChat/Alipay order frequency limit standing */
  orderLimit?: EpayOrderLimitStatus | null
  /** Unpaid QR orders; while one exists no new QR order can be created */
  pendingPayments?: PendingQRTopUp[]
  onOpenPendingPayment?: (payment: PendingQRTopUp) => void
  onCancelPendingPayment?: (payment: PendingQRTopUp) => void
}

export function RechargeFormCard({
  topupInfo,
  presetAmounts,
  selectedPreset,
  onSelectPreset,
  topupAmount,
  onTopupAmountChange,
  paymentAmount,
  paymentFee = 0,
  calculating,
  onPaymentMethodSelect,
  paymentLoading,
  redemptionCode,
  onRedemptionCodeChange,
  onRedeem,
  redeeming,
  topupLink,
  loading,
  priceRatio = 1,
  usdExchangeRate = 1,
  onOpenBilling,
  creemProducts,
  enableCreemTopup,
  onCreemProductSelect,
  enableWaffoTopup,
  waffoPayMethods,
  waffoMinTopup,
  onWaffoMethodSelect,
  enableWaffoPancakeTopup,
  purchaseAgreementSigned,
  onOpenPurchaseAgreement,
  usdt,
  amountServerError,
  orderLimit,
  pendingPayments,
  onOpenPendingPayment,
  onCancelPendingPayment,
}: RechargeFormCardProps) {
  const { t } = useTranslation()
  const [localAmount, setLocalAmount] = useState(topupAmount.toString())
  // The red amount error appears after blur or a preset click, never while
  // the user is still typing a first value.
  const [amountErrorVisible, setAmountErrorVisible] = useState(false)
  const amountHintId = useId()
  const amountErrorId = useId()

  useEffect(() => {
    // Empty string must survive, otherwise the field can never be cleared
    setLocalAmount((prev) =>
      prev === '' && topupAmount === 0 ? prev : topupAmount.toString()
    )
  }, [topupAmount])

  const handleAmountChange = (value: string) => {
    setLocalAmount(value)
    if (!getEpayAmountIssueMessage(checkAmount(value))) {
      setAmountErrorVisible(false)
    }
    const numValue = Number.parseInt(value) || 0
    if (numValue >= 0) {
      onTopupAmountChange(numValue)
    }
  }

  const hasConfigurableTopup =
    topupInfo?.enable_online_topup ||
    topupInfo?.enable_stripe_topup ||
    enableWaffoTopup ||
    enableWaffoPancakeTopup
  // With no other online method, USDT is shown directly instead of a lone tile.
  const usdtSelected =
    usdt !== undefined && (usdt.selected || !hasConfigurableTopup)
  const hasAnyTopup = hasConfigurableTopup || enableCreemTopup || !!usdt
  const hasStandardPaymentMethods =
    Array.isArray(topupInfo?.pay_methods) && topupInfo.pay_methods.length > 0
  const epayFee = topupInfo?.epay_fee
  const showEpayFeeHint =
    hasStandardPaymentMethods &&
    epayFee?.enabled === true &&
    epayFee.rate > 0 &&
    epayFee.threshold > 0
  const hasWaffoPaymentMethods =
    Array.isArray(waffoPayMethods) && waffoPayMethods.length > 0
  const minTopup = getMinTopupAmount(topupInfo)
  // The whole-number and multiple rules only apply to the WeChat and Alipay
  // Epay methods; every other method keeps its own checks.
  const hasRestrictedMethods =
    topupInfo?.pay_methods?.some(isRestrictedEpayMethod) === true
  const amountMultiple = hasRestrictedMethods
    ? getEpayAmountMultiple(topupInfo)
    : 0
  const checkAmount = (value: string) =>
    checkEpayTopupAmount(value, minTopup, amountMultiple)
  const amountIssueMessage = hasRestrictedMethods
    ? getEpayAmountIssueMessage(checkAmount(localAmount))
    : null
  let shownAmountError: TranslatableMessage | null = null
  if (amountErrorVisible && amountIssueMessage) {
    shownAmountError = amountIssueMessage
  } else if (amountServerError) {
    shownAmountError = amountServerError
  }
  const amountDescribedBy = [
    amountMultiple > 0 ? amountHintId : undefined,
    shownAmountError ? amountErrorId : undefined,
  ]
    .filter(Boolean)
    .join(' ')
  const handlePresetClick = (preset: PresetAmount) => {
    if (hasRestrictedMethods) {
      setAmountErrorVisible(
        getEpayAmountIssueMessage(checkAmount(String(preset.value))) !== null
      )
    }
    onSelectPreset(preset)
  }
  const orderLimitReleaseAt = orderLimit?.limited ? orderLimit.release_at : 0
  const redemptionEnabled = topupInfo?.enable_redemption !== false
  const topUpBonusPercent = getTopUpBonusPercent(topupAmount, topupInfo?.bonus)

  if (loading) {
    return (
      <Card data-card-hover='false' className='gap-0 overflow-hidden py-0'>
        <CardHeader className='border-b p-3 !pb-3 sm:p-5 sm:!pb-5'>
          <Skeleton className='h-6 w-32' />
          <Skeleton className='mt-2 h-4 w-48' />
        </CardHeader>
        <CardContent className='space-y-4 p-3 sm:space-y-6 sm:p-5'>
          <div className='space-y-4 sm:space-y-6'>
            {/* Preset Amounts Skeleton */}
            <div className='space-y-3'>
              <Skeleton className='h-3 w-16' />
              <div className='grid grid-cols-2 gap-3 sm:grid-cols-4'>
                {Array.from({ length: 8 }, (_, index) => `preset-${index}`).map(
                  (key) => (
                    <Skeleton key={key} className='h-[72px] rounded-lg' />
                  )
                )}
              </div>
            </div>

            {/* Custom Amount Input Skeleton */}
            <div className='space-y-3'>
              <Skeleton className='h-3 w-28' />
              <Skeleton className='h-[42px] w-full' />
            </div>

            {/* Payment Methods Skeleton */}
            <div className='space-y-3'>
              <Skeleton className='h-3 w-32' />
              <div className='flex flex-wrap gap-3'>
                {['primary', 'secondary', 'tertiary'].map((key) => (
                  <Skeleton key={key} className='h-10 w-24 rounded-lg' />
                ))}
              </div>
            </div>
          </div>

          {/* Redemption Code Section Skeleton */}
          <div className='space-y-3 border-t pt-8'>
            <Skeleton className='h-3 w-24' />
            <div className='flex gap-2'>
              <Skeleton className='h-10 flex-1' />
              <Skeleton className='h-10 w-20' />
            </div>
          </div>
        </CardContent>
      </Card>
    )
  }

  return (
    <TitledCard
      title={t('Add Funds')}
      description={t('Choose an amount and payment method')}
      icon={<WalletCards className='h-4 w-4' />}
      iconTone='success'
      disableHoverEffect
      action={
        onOpenPurchaseAgreement || onOpenBilling ? (
          <div className='flex w-full gap-2 sm:w-auto'>
            {onOpenPurchaseAgreement && (
              <Button
                variant='outline'
                size='sm'
                onClick={onOpenPurchaseAgreement}
                aria-label={`${t('Pre-purchase Confirmation')}: ${
                  purchaseAgreementSigned ? t('Confirmed') : t('Not confirmed')
                }`}
                className={cn(
                  'flex-1 gap-2 sm:flex-none',
                  purchaseAgreementSigned
                    ? 'text-green-600 dark:text-green-500'
                    : 'text-amber-600 dark:text-amber-500'
                )}
              >
                {purchaseAgreementSigned ? (
                  <ShieldCheck className='h-4 w-4' aria-hidden='true' />
                ) : (
                  <ShieldAlert className='h-4 w-4' aria-hidden='true' />
                )}
                {t('Pre-purchase Confirmation')}
              </Button>
            )}
            {onOpenBilling && (
              <Button
                variant='outline'
                size='sm'
                onClick={onOpenBilling}
                className='flex-1 gap-2 sm:flex-none'
              >
                <Receipt className='h-4 w-4' />
                {t('Order History')}
              </Button>
            )}
          </div>
        ) : null
      }
      contentClassName='space-y-4 sm:space-y-6'
    >
      {/* Online Topup Section */}
      {hasAnyTopup ? (
        <div className='space-y-4 sm:space-y-6'>
          {hasConfigurableTopup && !usdtSelected && (
            <>
              {presetAmounts.length > 0 && (
                <div className='space-y-2.5 sm:space-y-3'>
                  <Label className='text-muted-foreground text-xs font-medium tracking-wider uppercase'>
                    {t('Amount')}
                  </Label>
                  <div className='grid grid-cols-2 gap-1.5 sm:gap-3 md:grid-cols-4'>
                    {presetAmounts.map((preset) => {
                      const discount =
                        preset.discount ||
                        topupInfo?.discount?.[preset.value] ||
                        1.0
                      const {
                        displayValue,
                        actualPrice,
                        savedAmount,
                        hasDiscount,
                      } = calculatePresetPricing(
                        preset.value,
                        priceRatio,
                        discount,
                        usdExchangeRate
                      )
                      const presetBonusPercent = getTopUpBonusPercent(
                        preset.value,
                        topupInfo?.bonus
                      )
                      return (
                        <Button
                          key={preset.value}
                          variant='outline'
                          className={cn(
                            'flex min-h-16 flex-col items-start rounded-lg px-3 py-2.5 text-left whitespace-normal sm:min-h-[72px] sm:p-4',
                            selectedPreset === preset.value
                              ? 'border-foreground bg-foreground/5 dark:border-foreground dark:bg-foreground/10'
                              : 'border-muted'
                          )}
                          onClick={() => handlePresetClick(preset)}
                        >
                          <div className='flex w-full items-center justify-between gap-1'>
                            <div className='text-base font-semibold sm:text-lg'>
                              {formatNumber(displayValue)}
                            </div>
                            <div className='flex flex-col items-end text-xs font-medium text-green-600'>
                              {hasDiscount && (
                                <span>{getDiscountLabel(discount, t)}</span>
                              )}
                              {presetBonusPercent > 0 && (
                                <span>
                                  {t('Bonus {{percent}}%', {
                                    percent: presetBonusPercent,
                                  })}
                                </span>
                              )}
                            </div>
                          </div>
                          <div className='text-muted-foreground mt-1.5 w-full text-xs sm:mt-2'>
                            {hasDiscount && savedAmount > 0 ? (
                              <Trans
                                t={t}
                                i18nKey='Pay {{amount}} <savings>• Save {{saved}}</savings>'
                                values={{
                                  amount: formatCurrency(actualPrice),
                                  saved: formatCurrency(savedAmount),
                                }}
                                components={{
                                  savings: <span className='text-green-600' />,
                                }}
                              />
                            ) : (
                              t('Pay {{amount}}', {
                                amount: formatCurrency(actualPrice),
                              })
                            )}
                          </div>
                        </Button>
                      )
                    })}
                  </div>
                </div>
              )}

              <div className='space-y-2.5 sm:space-y-3'>
                <Label
                  htmlFor='topup-amount'
                  className='text-muted-foreground text-xs font-medium tracking-wider uppercase'
                >
                  {t('Custom Amount')}
                </Label>
                <div className='grid grid-cols-[minmax(0,1fr)_minmax(110px,0.55fr)] gap-2 lg:grid-cols-[minmax(0,1fr)_auto] lg:items-center'>
                  <Input
                    id='topup-amount'
                    type='number'
                    value={localAmount}
                    onChange={(e) => handleAmountChange(e.target.value)}
                    onBlur={() => {
                      if (amountIssueMessage) setAmountErrorVisible(true)
                    }}
                    aria-invalid={shownAmountError ? true : undefined}
                    aria-describedby={amountDescribedBy || undefined}
                    min={minTopup}
                    placeholder={t('Minimum {{amount}}', { amount: minTopup })}
                    className='h-9 text-base sm:h-10 sm:text-lg'
                  />
                  <div className='bg-muted/30 flex min-h-9 items-center justify-between gap-2 rounded-md border px-3 lg:min-w-52'>
                    <span className='text-muted-foreground truncate text-xs'>
                      {t('Amount to pay:')}
                    </span>
                    {calculating ? (
                      <Skeleton className='h-5 w-16' />
                    ) : (
                      <span className='text-sm font-semibold'>
                        {formatCurrency(paymentAmount)}
                      </span>
                    )}
                  </div>
                </div>
                {amountMultiple > 0 && (
                  <p
                    id={amountHintId}
                    className='text-muted-foreground text-xs'
                  >
                    {t('Amount must be a multiple of {{min}}', {
                      min: amountMultiple,
                    })}
                  </p>
                )}
                {shownAmountError && (
                  <FieldError id={amountErrorId} className='text-xs'>
                    {t(shownAmountError.key, shownAmountError.params)}
                  </FieldError>
                )}
                {topUpBonusPercent > 0 && (
                  <p className='text-xs font-medium text-green-600'>
                    {t(
                      'This top-up earns a {{percent}}% bonus, credited with your balance after payment.',
                      { percent: topUpBonusPercent }
                    )}
                  </p>
                )}
                {!calculating && paymentFee > 0 && (
                  <p className='text-muted-foreground text-xs'>
                    {t('Includes a payment fee of {{fee}}.', {
                      fee: formatCurrency(paymentFee),
                    })}
                  </p>
                )}
                {showEpayFeeHint && (
                  <p className='text-muted-foreground text-xs'>
                    {t(
                      'Orders paying less than {{threshold}} add a {{rate}}% payment fee. Orders at or above it have no fee.',
                      {
                        threshold: formatCurrency(epayFee.threshold),
                        rate: epayFee.rate,
                      }
                    )}
                  </p>
                )}
              </div>
            </>
          )}

          {(hasConfigurableTopup || usdt) && (
            <div className='space-y-2.5 sm:space-y-3'>
              <Label className='text-muted-foreground text-xs font-medium tracking-wider uppercase'>
                {t('Payment Method')}
              </Label>
              {!usdtSelected &&
                pendingPayments?.map((pending) => (
                  <Alert key={pending.trade_no}>
                    <AlertDescription className='flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between'>
                      <span>
                        {t('You have an unpaid {{method}} order', {
                          method:
                            pending.payment_method === 'alipay'
                              ? t('Alipay')
                              : t('WeChat'),
                        })}
                        : {formatCurrency(pending.money)}
                        {pending.expires_at > 0 && (
                          <>
                            {' · '}
                            {t('Expires at {{time}}', {
                              time: formatTimestampToDate(pending.expires_at),
                            })}
                          </>
                        )}
                      </span>
                      <span className='flex gap-2'>
                        <Button
                          size='sm'
                          onClick={() => onOpenPendingPayment?.(pending)}
                        >
                          {t('Open unpaid order')}
                        </Button>
                        <Button
                          size='sm'
                          variant='outline'
                          onClick={() => onCancelPendingPayment?.(pending)}
                        >
                          {t('Cancel unpaid order')}
                        </Button>
                      </span>
                    </AlertDescription>
                  </Alert>
                ))}
              {orderLimitReleaseAt > 0 && !usdtSelected && (
                <Alert variant='destructive'>
                  <AlertDescription>
                    {t(EPAY_ORDER_LIMIT_MESSAGE_KEY)}{' '}
                    {t('The limit lifts automatically at {{time}}.', {
                      time: formatTimestampToDate(orderLimitReleaseAt),
                    })}
                  </AlertDescription>
                </Alert>
              )}
              {hasStandardPaymentMethods || usdt ? (
                <div className='grid grid-cols-2 gap-1.5 sm:gap-3 lg:grid-cols-3'>
                  {topupInfo?.pay_methods?.map((method) => {
                    const minTopup = Math.max(
                      method.min_topup || 0,
                      getMinTopupAmount(topupInfo)
                    )
                    // In USDT mode these buttons only switch back to the amount form.
                    const belowMin = !usdtSelected && minTopup > topupAmount
                    // Only WeChat and Alipay follow the whole-number and
                    // multiple rules, matched by type alone.
                    const amountRuleMessage =
                      !usdtSelected && isRestrictedEpayMethod(method)
                        ? amountIssueMessage
                        : null
                    // Any unpaid QR order locks both WeChat and Alipay: one
                    // outstanding order per account is all the gateway sees.
                    const pendingLock =
                      !usdtSelected &&
                      isRestrictedEpayMethod(method) &&
                      (pendingPayments?.length ?? 0) > 0
                    const disabled =
                      belowMin || amountRuleMessage !== null || pendingLock
                    let disabledReason: string | undefined
                    let disabledLabel: string | undefined
                    if (pendingLock) {
                      disabledReason = t(
                        'Finish or cancel your unpaid order first'
                      )
                      disabledLabel = disabledReason
                    } else if (belowMin) {
                      disabledReason = t('Minimum topup amount: {{amount}}', {
                        amount: minTopup,
                      })
                      disabledLabel = `${t('Minimum:')} ${minTopup}`
                    } else if (amountRuleMessage) {
                      disabledReason = t(
                        amountRuleMessage.key,
                        amountRuleMessage.params
                      )
                      disabledLabel = disabledReason
                    }

                    const button = (
                      <Button
                        key={method.type}
                        variant='outline'
                        onClick={() =>
                          usdtSelected
                            ? usdt?.onExit()
                            : onPaymentMethodSelect(method)
                        }
                        disabled={disabled || !!paymentLoading}
                        title={disabledReason}
                        aria-label={
                          disabledReason
                            ? `${method.name}. ${disabledReason}`
                            : method.name
                        }
                        className='min-h-14 min-w-0 justify-start gap-2 rounded-lg px-3 py-2 text-left'
                      >
                        {paymentLoading === method.type ? (
                          <Loader2 className='h-4 w-4 animate-spin' />
                        ) : (
                          getPaymentIcon(
                            method.type,
                            'h-4 w-4',
                            method.icon,
                            method.name
                          )
                        )}
                        <span className='flex min-w-0 flex-col items-start gap-0.5'>
                          <span className='max-w-full truncate'>
                            {method.name}
                          </span>
                          {disabledLabel && (
                            <span className='text-muted-foreground max-w-full truncate text-[11px] leading-4 font-normal'>
                              {disabledLabel}
                            </span>
                          )}
                        </span>
                      </Button>
                    )

                    return disabled ? (
                      <TooltipProvider key={method.type}>
                        <Tooltip>
                          <TooltipTrigger render={button} />
                          <TooltipContent>{disabledReason}</TooltipContent>
                        </Tooltip>
                      </TooltipProvider>
                    ) : (
                      button
                    )
                  })}
                  {usdt && (
                    <Button
                      variant='outline'
                      onClick={usdtSelected ? undefined : usdt.onSelect}
                      aria-pressed={usdtSelected}
                      className={cn(
                        'min-h-14 min-w-0 justify-start gap-2 rounded-lg px-3 py-2 text-left',
                        usdtSelected &&
                          'border-foreground bg-foreground/5 dark:border-foreground dark:bg-foreground/10'
                      )}
                    >
                      <Coins
                        className='h-4 w-4'
                        style={{ color: '#26A17B' }}
                        aria-hidden='true'
                      />
                      <span className='flex min-w-0 flex-col items-start gap-0.5'>
                        <span className='max-w-full truncate'>{t('USDT')}</span>
                        <span className='text-muted-foreground max-w-full truncate text-[11px] leading-4 font-normal'>
                          {t('On-chain transfer')}
                        </span>
                      </span>
                    </Button>
                  )}
                </div>
              ) : null}
              {!hasStandardPaymentMethods &&
                !hasWaffoPaymentMethods &&
                !usdt && (
                  <Alert>
                    <AlertDescription>
                      {t(
                        'No payment methods available. Please contact administrator.'
                      )}
                    </AlertDescription>
                  </Alert>
                )}
            </div>
          )}

          {usdtSelected && usdt?.panel}

          {hasConfigurableTopup &&
            !usdtSelected &&
            enableWaffoTopup &&
            hasWaffoPaymentMethods &&
            onWaffoMethodSelect && (
              <div className='space-y-2.5 sm:space-y-3'>
                <Label className='text-muted-foreground text-xs font-medium tracking-wider uppercase'>
                  {t('Waffo Payment')}
                </Label>
                <div className='grid grid-cols-2 gap-1.5 sm:gap-3 lg:grid-cols-3'>
                  {waffoPayMethods?.map((method, index) => {
                    const loadingKey = `waffo-${index}`
                    const methodKey = `${method.payMethodType ?? 'unknown'}-${method.payMethodName ?? method.name}`
                    const waffoMin = waffoMinTopup || 0
                    const belowMin = waffoMin > topupAmount
                    const disabledReason = belowMin
                      ? t('Minimum topup amount: {{amount}}', {
                          amount: waffoMin,
                        })
                      : undefined
                    const disabledLabel = belowMin
                      ? `${t('Minimum:')} ${waffoMin}`
                      : undefined

                    let methodIcon = getPaymentIcon('waffo')
                    if (paymentLoading === loadingKey) {
                      methodIcon = <Loader2 className='h-4 w-4 animate-spin' />
                    } else if (method.icon) {
                      methodIcon = (
                        <img
                          src={method.icon}
                          alt={method.name}
                          className='h-4 w-4 object-contain'
                        />
                      )
                    }

                    const button = (
                      <Button
                        key={methodKey}
                        variant='outline'
                        onClick={() => onWaffoMethodSelect(method, index)}
                        disabled={belowMin || !!paymentLoading}
                        title={disabledReason}
                        aria-label={
                          disabledReason
                            ? `${method.name}. ${disabledReason}`
                            : method.name
                        }
                        className='min-h-14 min-w-0 justify-start gap-2 rounded-lg px-3 py-2 text-left'
                      >
                        {methodIcon}
                        <span className='flex min-w-0 flex-col items-start gap-0.5'>
                          <span className='max-w-full truncate'>
                            {method.name}
                          </span>
                          {disabledLabel && (
                            <span className='text-muted-foreground max-w-full truncate text-[11px] leading-4 font-normal'>
                              {disabledLabel}
                            </span>
                          )}
                        </span>
                      </Button>
                    )

                    return belowMin ? (
                      <TooltipProvider key={methodKey}>
                        <Tooltip>
                          <TooltipTrigger render={button} />
                          <TooltipContent>{disabledReason}</TooltipContent>
                        </Tooltip>
                      </TooltipProvider>
                    ) : (
                      button
                    )
                  })}
                </div>
              </div>
            )}
        </div>
      ) : (
        <Alert>
          <AlertDescription>
            {t(
              'Online topup is not enabled. Please use redemption code or contact administrator.'
            )}
          </AlertDescription>
        </Alert>
      )}

      {/* Creem Products Section */}
      {enableCreemTopup &&
        Array.isArray(creemProducts) &&
        creemProducts.length > 0 &&
        onCreemProductSelect && (
          <div className='space-y-2.5 border-t pt-4 sm:space-y-3 sm:pt-6'>
            <Label className='text-muted-foreground text-xs font-medium tracking-wider uppercase'>
              {t('Creem Payment')}
            </Label>
            <CreemProductsSection
              products={creemProducts}
              onProductSelect={onCreemProductSelect}
            />
          </div>
        )}

      {/* Redemption Code Section */}
      {redemptionEnabled ? (
        <div className='space-y-2.5 border-t pt-4 sm:space-y-3 sm:pt-6'>
          <div className='flex items-center gap-2'>
            <IconBadge tone='warning' size='xs'>
              <Gift />
            </IconBadge>
            <Label
              htmlFor='redemption-code'
              className='text-muted-foreground text-xs font-medium tracking-wider uppercase'
            >
              {t('Have a Code?')}
            </Label>
          </div>
          <div className='grid grid-cols-[minmax(0,1fr)_auto] gap-2'>
            <Input
              id='redemption-code'
              value={redemptionCode}
              onChange={(e) => onRedemptionCodeChange(e.target.value)}
              placeholder={t('Enter your redemption code')}
              className='h-9 min-w-0'
            />
            <Button
              onClick={onRedeem}
              disabled={redeeming}
              variant='outline'
              className='h-9 px-4'
            >
              {redeeming && <Loader2 className='mr-2 h-4 w-4 animate-spin' />}
              {t('Redeem')}
            </Button>
          </div>
          {topupLink && (
            <p className='text-muted-foreground text-xs'>
              {t('Need a redemption code?')}{' '}
              <a
                href={topupLink}
                target='_blank'
                rel='noopener noreferrer'
                className='inline-flex items-center gap-1 underline-offset-4 hover:underline'
              >
                {t('Get one here')}
                <ExternalLink className='h-3 w-3' />
              </a>
            </p>
          )}
        </div>
      ) : (
        <Alert className='border-t'>
          <AlertDescription>
            {t(
              'Redemption codes are disabled until the administrator confirms compliance terms.'
            )}
          </AlertDescription>
        </Alert>
      )}
    </TitledCard>
  )
}
