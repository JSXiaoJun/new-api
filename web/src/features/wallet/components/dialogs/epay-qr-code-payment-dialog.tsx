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
import { Ban, Check, Copy, Loader2, RefreshCw } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'

import {
  cancelTopupPayment,
  confirmTopupQRCode,
  getTopupPaymentStatus,
  isApiSuccess,
  refreshTopupQRCode,
} from '../../api'
import type { EpayQRCodePaymentData } from '../../types'

interface EpayQRCodePaymentDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  payment: EpayQRCodePaymentData | null
  onPaid?: () => void | Promise<void>
  onRefreshed?: (payment: EpayQRCodePaymentData) => void
}

type PaymentDisplayStatus = 'pending' | 'success' | 'expired'

const PAYMENT_STATUS_POLL_MS = 3000
const PAYMENT_STATUS_RETRY_MS = 15000

function formatRemainingTime(totalSeconds: number) {
  const minutes = Math.floor(totalSeconds / 60)
  const seconds = totalSeconds % 60
  return `${minutes.toString().padStart(2, '0')}:${seconds
    .toString()
    .padStart(2, '0')}`
}

export function EpayQRCodePaymentDialog(props: EpayQRCodePaymentDialogProps) {
  const { t } = useTranslation()
  const { copiedText, copyToClipboard } = useCopyToClipboard({ notify: false })
  const payment = props.payment
  const paymentTradeNo = payment?.trade_no
  const onPaid = props.onPaid
  const onRefreshed = props.onRefreshed
  const onOpenChange = props.onOpenChange
  const [paymentState, setPaymentState] = useState<{
    tradeNo: string | null
    status: PaymentDisplayStatus
  }>({ tradeNo: null, status: 'pending' })
  const [qrcode, setQrcode] = useState(payment?.qrcode ?? '')
  const [qrcodeExpiresAt, setQrcodeExpiresAt] = useState(
    payment?.qrcode_expires_at ?? 0
  )
  const [autoRefresh, setAutoRefresh] = useState(
    payment?.qrcode_auto_refresh !== false
  )
  const [refreshing, setRefreshing] = useState(false)
  const [refreshLimitReached, setRefreshLimitReached] = useState(
    payment?.qrcode_refresh_limit_reached === true
  )
  const [checking, setChecking] = useState(false)
  const [cancelling, setCancelling] = useState(false)
  const [confirmOpen, setConfirmOpen] = useState(false)
  const [confirmCode, setConfirmCode] = useState('')
  const [confirming, setConfirming] = useState(false)
  const [nowSeconds, setNowSeconds] = useState(() =>
    Math.floor(Date.now() / 1000)
  )
  const completedRef = useRef(false)
  const refreshingRef = useRef(false)
  const checkingRef = useRef(false)
  const status =
    paymentState.tradeNo === paymentTradeNo ? paymentState.status : 'pending'
  const remainingSeconds = Math.max(0, (payment?.expires_at ?? 0) - nowSeconds)
  const displayStatus =
    status === 'pending' && payment?.expires_at && remainingSeconds === 0
      ? 'expired'
      : status
  const qrRemaining = qrcodeExpiresAt
    ? Math.max(0, qrcodeExpiresAt - nowSeconds)
    : 0
  const qrExpired = qrcodeExpiresAt > 0 && qrRemaining === 0

  // The dialog may be reopened for the same order (unpaid-order entry), so the
  // server's newest code wins over whatever an earlier open had.
  useEffect(() => {
    if (!payment) return
    setQrcode(payment.qrcode)
    setQrcodeExpiresAt(payment.qrcode_expires_at ?? 0)
    setAutoRefresh(payment.qrcode_auto_refresh !== false)
    setRefreshLimitReached(payment.qrcode_refresh_limit_reached === true)
  }, [payment])

  const checkPaymentStatus = useCallback(async () => {
    if (!paymentTradeNo || completedRef.current || cancelling) return true
    if (checkingRef.current) return true

    checkingRef.current = true
    setChecking(true)
    try {
      const response = await getTopupPaymentStatus(paymentTradeNo)
      if (completedRef.current) return true
      if (!isApiSuccess(response) || !response.data) return false

      if (response.data.status === 'success') {
        completedRef.current = true
        setPaymentState({ tradeNo: paymentTradeNo, status: 'success' })
        await onPaid?.()
        return true
      }

      if (
        response.data.status === 'expired' ||
        response.data.status === 'cancelled' ||
        response.data.status === 'failed'
      ) {
        completedRef.current = true
        setPaymentState({ tradeNo: paymentTradeNo, status: 'expired' })
      }
      return true
    } catch {
      // Keep polling quietly; the user can use the manual check button when
      // they want immediate feedback after a transient network failure.
      return false
    } finally {
      checkingRef.current = false
      setChecking(false)
    }
  }, [cancelling, onPaid, paymentTradeNo])

  const refreshQRCode = useCallback(
    async (notify = false) => {
      if (!paymentTradeNo || refreshingRef.current || completedRef.current) {
        return
      }
      refreshingRef.current = true
      setRefreshing(true)
      try {
        const response = await refreshTopupQRCode(paymentTradeNo)
        if (!isApiSuccess(response) || !response.data) {
          // Keep the old code on screen; the user can retry with the button.
          setAutoRefresh(false)
          toast.error(response.message || t('Failed to refresh the QR code'))
          return
        }
        setQrcode(response.data.qrcode)
        setQrcodeExpiresAt(response.data.qrcode_expires_at ?? 0)
        setAutoRefresh(response.data.qrcode_auto_refresh !== false)
        if (notify) {
          toast.success(t('QR code refreshed'))
        }
        onRefreshed?.(response.data)
      } catch {
        setAutoRefresh(false)
        toast.error(t('Failed to refresh the QR code'))
      } finally {
        refreshingRef.current = false
        setRefreshing(false)
      }
    },
    [onRefreshed, paymentTradeNo, t]
  )

  // The code rotates on its own while the dialog stays open. A limit or a
  // failed refresh stops the timer and leaves the manual button in charge.
  useEffect(() => {
    if (!props.open || !paymentTradeNo || displayStatus !== 'pending') return
    if (!qrExpired || !autoRefresh || refreshLimitReached) return
    void refreshQRCode()
  }, [
    autoRefresh,
    displayStatus,
    paymentTradeNo,
    props.open,
    qrExpired,
    refreshLimitReached,
    refreshQRCode,
  ])

  useEffect(() => {
    if (!props.open || !paymentTradeNo || displayStatus !== 'pending') return

    completedRef.current = false
    let cancelled = false
    let timer: number | undefined
    const poll = async () => {
      const checked = await checkPaymentStatus()
      if (cancelled) return
      timer = window.setTimeout(
        () => {
          void poll()
        },
        checked ? PAYMENT_STATUS_POLL_MS : PAYMENT_STATUS_RETRY_MS
      )
    }

    timer = window.setTimeout(() => {
      void poll()
    }, PAYMENT_STATUS_POLL_MS)
    return () => {
      cancelled = true
      if (timer !== undefined) window.clearTimeout(timer)
    }
  }, [checkPaymentStatus, displayStatus, props.open, paymentTradeNo])

  useEffect(() => {
    if (!props.open || !paymentTradeNo) return

    const timer = window.setInterval(() => {
      setNowSeconds(Math.floor(Date.now() / 1000))
    }, 1000)

    return () => window.clearInterval(timer)
  }, [props.open, paymentTradeNo])

  const handleCopyLink = async () => {
    if (qrcode) {
      await copyToClipboard(qrcode)
    }
  }

  const handleManualCheck = async () => {
    await checkPaymentStatus()
  }

  // The phone page shows an eight-digit code when it cannot open a code that
  // this desktop session has not seen. Approving it here lets that device pay.
  const handleConfirmPhone = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    const code = confirmCode.trim()
    if (!paymentTradeNo || confirming || !/^\d{8}$/.test(code)) return
    setConfirming(true)
    try {
      const response = await confirmTopupQRCode(paymentTradeNo, code)
      if (!isApiSuccess(response)) {
        toast.error(response.message || t('The code is invalid or has expired'))
        return
      }
      toast.success(t('Phone confirmed'))
      setConfirmOpen(false)
      setConfirmCode('')
    } catch {
      toast.error(t('The code is invalid or has expired'))
    } finally {
      setConfirming(false)
    }
  }

  const handleCancel = useCallback(async () => {
    if (!paymentTradeNo || cancelling) return
    if (status === 'success' || completedRef.current) {
      onOpenChange(false)
      return
    }

    setCancelling(true)
    try {
      // Check the gateway once more before expiring the order. This closes
      // the race where the user paid but the asynchronous callback is late.
      const latest = await getTopupPaymentStatus(paymentTradeNo)
      if (!isApiSuccess(latest) || !latest.data) {
        toast.error(t('Failed to cancel payment'))
        return
      }
      if (latest.data.status === 'success') {
        completedRef.current = true
        setPaymentState({ tradeNo: paymentTradeNo, status: 'success' })
        await onPaid?.()
        onOpenChange(false)
        return
      }

      completedRef.current = true
      const response = await cancelTopupPayment(paymentTradeNo)
      if (!isApiSuccess(response)) {
        completedRef.current = false
        toast.error(response.message || t('Failed to cancel payment'))
        return
      }

      setPaymentState({ tradeNo: paymentTradeNo, status: 'expired' })
      onOpenChange(false)
    } catch {
      completedRef.current = false
      toast.error(t('Failed to cancel payment'))
    } finally {
      setCancelling(false)
    }
  }, [cancelling, onOpenChange, onPaid, paymentTradeNo, status, t])

  // Closing the dialog only hides it: the order stays open and the wallet card
  // keeps offering "Open unpaid order". Cancelling is the explicit button.
  const handleOpenChange = useCallback(
    (nextOpen: boolean) => {
      onOpenChange(nextOpen)
    },
    [onOpenChange]
  )

  if (!payment) return null

  let statusText = t('Waiting for payment...')
  if (displayStatus === 'success') {
    statusText = t('Payment successful')
  } else if (displayStatus === 'expired') {
    statusText = t('Payment expired')
  }

  let statusClassName =
    'text-muted-foreground flex items-center gap-2 text-sm font-medium'
  if (displayStatus === 'success') {
    statusClassName =
      'flex items-center gap-2 text-sm font-medium text-green-600'
  } else if (displayStatus === 'expired') {
    statusClassName = 'text-destructive text-sm font-medium'
  }

  const isAlipay = payment.payment_method === 'alipay'
  const qrUsable =
    qrcode !== '' && displayStatus === 'pending' && !refreshLimitReached

  return (
    <Dialog
      open={props.open}
      onOpenChange={handleOpenChange}
      title={
        <span className='flex items-center gap-2'>
          <span
            className='inline-flex h-2.5 w-2.5 rounded-full'
            style={{ backgroundColor: isAlipay ? '#1677ff' : '#07c160' }}
          />
          {isAlipay ? t('Alipay Scan to Pay') : t('WeChat Scan to Pay')}
        </span>
      }
      description={t(
        'Scan with {{method}}. Your balance updates after payment is confirmed.',
        { method: isAlipay ? t('Alipay') : t('WeChat') }
      )}
      contentClassName='max-sm:w-[calc(100vw-1.5rem)] sm:max-w-md'
      bodyClassName='flex flex-col items-center gap-4'
    >
      {qrUsable ? (
        <div
          className={`rounded-[28px] bg-white p-4 shadow-sm ring-1 ring-black/10 transition-opacity ${
            qrExpired ? 'opacity-40' : 'opacity-100'
          }`}
        >
          <QRCodeSVG value={qrcode} size={240} includeMargin />
        </div>
      ) : (
        <div className='text-muted-foreground bg-muted flex min-h-60 w-60 items-center justify-center rounded-[28px] p-6 text-center text-sm'>
          {displayStatus === 'expired' || refreshLimitReached
            ? t('Payment expired')
            : t(
                'Payment link is temporarily unavailable. Cancel this order and try again.'
              )}
        </div>
      )}

      {(qrRemaining > 0 || refreshing) && displayStatus === 'pending' && (
        <div className='text-center'>
          {refreshing ? (
            <div className='text-muted-foreground flex items-center justify-center gap-2 text-sm'>
              <Loader2 className='h-4 w-4 animate-spin' />
              {t('Refreshing the QR code...')}
            </div>
          ) : (
            <>
              <div className='text-muted-foreground text-xs'>
                {t('QR code refreshes in {{seconds}}s', {
                  seconds: payment.qrcode_ttl_seconds ?? 60,
                })}
              </div>
              <div
                role='timer'
                aria-live='off'
                aria-label={t('QR code refreshes in {{seconds}}s', {
                  seconds: qrRemaining,
                })}
                className={`mt-1 font-mono text-3xl font-bold tabular-nums sm:text-4xl ${
                  qrRemaining <= 10 ? 'text-destructive' : ''
                }`}
              >
                {formatRemainingTime(qrRemaining)}
              </div>
            </>
          )}
        </div>
      )}

      {refreshLimitReached && (
        <div className='text-destructive text-center text-sm'>
          {t(
            'The QR code cannot be refreshed again. Cancel this order and start a new one.'
          )}
        </div>
      )}

      {qrExpired && !autoRefresh && !refreshLimitReached && (
        <Button
          variant='outline'
          onClick={() => void refreshQRCode(true)}
          disabled={refreshing}
          className='gap-2'
        >
          <RefreshCw
            className={`h-4 w-4 ${refreshing ? 'animate-spin' : ''}`}
          />
          {t('Refresh QR Code')}
        </Button>
      )}

      {qrUsable && (
        <Button
          variant='outline'
          size='sm'
          onClick={handleCopyLink}
          className='gap-2'
        >
          {copiedText === qrcode && <Check className='h-4 w-4' />}
          {copiedText !== qrcode && <Copy className='h-4 w-4' />}
          {t('Copy Payment Link')}
        </Button>
      )}

      <div className='text-muted-foreground w-full text-center text-xs'>
        {t('Order Number')}:{' '}
        <span className='font-mono'>{payment.trade_no}</span>
      </div>

      <div className={statusClassName}>
        {displayStatus === 'success' && <Check className='h-4 w-4' />}
        {displayStatus !== 'success' && checking && (
          <Loader2 className='h-4 w-4 animate-spin' />
        )}
        {statusText}
      </div>

      {displayStatus === 'pending' && (
        <div className='text-muted-foreground text-center text-xs'>
          {t('Order time remaining')}: {formatRemainingTime(remainingSeconds)}
        </div>
      )}

      {displayStatus === 'pending' && (
        <div className='w-full'>
          {confirmOpen ? (
            <form
              className='flex flex-col items-center gap-2'
              onSubmit={handleConfirmPhone}
            >
              <p className='text-muted-foreground text-center text-xs'>
                {t(
                  'Enter the 8-digit code shown on the new phone to approve it.'
                )}
              </p>
              <div className='flex w-full gap-2'>
                <Input
                  value={confirmCode}
                  onChange={(event) =>
                    setConfirmCode(
                      event.target.value.replaceAll(/\D/g, '').slice(0, 8)
                    )
                  }
                  inputMode='numeric'
                  autoComplete='one-time-code'
                  aria-label={t('8-digit confirmation code')}
                  className='text-center font-mono tracking-widest'
                />
                <Button
                  type='submit'
                  disabled={confirming || confirmCode.length !== 8}
                >
                  {t('Confirm phone')}
                </Button>
              </div>
            </form>
          ) : (
            <Button
              variant='link'
              size='sm'
              className='w-full'
              onClick={() => setConfirmOpen(true)}
            >
              {t('A new phone is scanning? Enter its code')}
            </Button>
          )}
        </div>
      )}

      <div className='flex w-full flex-col-reverse gap-2 sm:flex-row sm:justify-center'>
        <Button
          variant='outline'
          onClick={handleManualCheck}
          disabled={checking || displayStatus === 'success'}
          className='gap-2'
        >
          <RefreshCw className='h-4 w-4' />
          {t('Check Payment Result')}
        </Button>
        <Button
          variant='ghost'
          onClick={() => void handleCancel()}
          disabled={cancelling}
          className='gap-2'
        >
          {displayStatus === 'pending' && <Ban className='h-4 w-4' />}
          {displayStatus === 'pending'
            ? t('Cancel Payment')
            : t('Back to Wallet')}
        </Button>
      </div>
    </Dialog>
  )
}
