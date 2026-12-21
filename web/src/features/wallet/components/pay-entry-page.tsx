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
import { Link } from '@tanstack/react-router'
import { Loader2, QrCode, RefreshCw, ShieldAlert } from 'lucide-react'
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { api } from '@/lib/api'

import { formatCurrency } from '../lib/format'
import type { ApiResponse } from '../types'

type EntryState =
  | 'loading'
  | 'redirect'
  | 'confirm_required'
  | 'waiting'
  | 'expired'

interface EntryData {
  state?: string
  link?: string
  confirm_code?: string
  expires_in?: number
  money?: number
  payment_method?: string
  order_expires_in?: number
}

interface EntryFetchResult {
  entry: EntryData | null
  failed: boolean
}

const STATE_POLL_INTERVAL_MS = 3000
const STATE_POLL_RETRY_MS = 15000

async function fetchEntry(
  token: string,
  which: 'session' | 'state'
): Promise<EntryFetchResult> {
  try {
    const res = await api.get(
      `/api/pay/qr/${encodeURIComponent(token)}/${which}`,
      {
        skipBusinessError: true,
      } as Record<string, unknown>
    )
    const body = res.data as ApiResponse<EntryData>
    return { entry: body.data ?? null, failed: false }
  } catch {
    return { entry: null, failed: true }
  }
}

/**
 * The page a phone lands on after scanning a WeChat/Alipay Epay QR code. It is
 * anonymous and mobile-first: it asks the server whether this code still works
 * and then either jumps to the gateway or shows the eight-digit code the user
 * types on their computer.
 */
export function PayEntryPage(props: { token: string }) {
  const { t } = useTranslation()
  const [state, setState] = useState<EntryState>('loading')
  const [data, setData] = useState<EntryData>({})
  const [nowSeconds, setNowSeconds] = useState(() =>
    Math.floor(Date.now() / 1000)
  )
  const [deadline, setDeadline] = useState(0)
  const redirectedRef = useRef(false)

  const goToGateway = useCallback((link: string) => {
    if (redirectedRef.current || !link) return
    redirectedRef.current = true
    window.location.replace(link)
  }, [])

  const loadSession = useCallback(async () => {
    const { entry, failed } = await fetchEntry(props.token, 'session')
    if (failed || !entry) {
      setState('expired')
      return
    }
    setData(entry)
    if (typeof entry.expires_in === 'number' && entry.expires_in > 0) {
      setDeadline(Math.floor(Date.now() / 1000) + entry.expires_in)
    }
    if (entry.state === 'redirect' && entry.link) {
      setState('redirect')
      goToGateway(entry.link)
      return
    }
    if (entry.state === 'confirm_required') {
      setState('confirm_required')
      return
    }
    if (entry.state === 'waiting') {
      setState('waiting')
      return
    }
    setState('expired')
  }, [goToGateway, props.token])

  useEffect(() => {
    void loadSession()
  }, [loadSession])

  // While the desktop user has not approved this device, keep asking the
  // server; a "redirect" answer means it was approved. Poll one request at a
  // time and wait longer after a failed check so an exhausted rate-limit
  // bucket is not hammered; stop once the token or order has expired.
  useEffect(() => {
    if (state !== 'waiting' && state !== 'confirm_required') return
    let cancelled = false
    let timer: number | undefined

    const poll = async () => {
      const { entry, failed } = await fetchEntry(props.token, 'state')
      if (cancelled) return
      if (failed || !entry) {
        if (deadline > 0 && Math.floor(Date.now() / 1000) >= deadline) {
          setState('expired')
          return
        }
        timer = window.setTimeout(() => {
          void poll()
        }, STATE_POLL_RETRY_MS)
        return
      }
      setData((previous) => ({ ...previous, ...entry }))
      if (typeof entry.expires_in === 'number' && entry.expires_in > 0) {
        setDeadline(Math.floor(Date.now() / 1000) + entry.expires_in)
      }
      if (entry.state === 'redirect' && entry.link) {
        setState('redirect')
        goToGateway(entry.link)
        return
      }
      if (entry.state === 'expired') {
        setState('expired')
        return
      }
      if (entry.state === 'waiting' || entry.state === 'confirm_required') {
        setState(entry.state)
        timer = window.setTimeout(() => {
          void poll()
        }, STATE_POLL_INTERVAL_MS)
        return
      }
      timer = window.setTimeout(() => {
        void poll()
      }, STATE_POLL_RETRY_MS)
    }

    timer = window.setTimeout(() => {
      void poll()
    }, STATE_POLL_INTERVAL_MS)
    return () => {
      cancelled = true
      if (timer !== undefined) window.clearTimeout(timer)
    }
  }, [deadline, goToGateway, props.token, state])

  useEffect(() => {
    const timer = window.setInterval(() => {
      setNowSeconds(Math.floor(Date.now() / 1000))
    }, 1000)
    return () => window.clearInterval(timer)
  }, [])

  const countdown = deadline > 0 ? Math.max(0, deadline - nowSeconds) : 0

  return (
    <div className='bg-background flex min-h-dvh items-center justify-center px-4 py-8'>
      <div className='w-full max-w-md text-center'>
        <div className='bg-primary/10 mx-auto mb-6 flex h-14 w-14 items-center justify-center rounded-2xl'>
          <QrCode className='text-primary h-7 w-7' />
        </div>
        <h1 className='text-2xl font-bold'>{t('Scan to Pay')}</h1>
        {typeof data.money === 'number' && data.money > 0 && (
          <p className='text-muted-foreground mt-2 text-lg'>
            {formatCurrency(data.money)}
          </p>
        )}

        <div className='mt-8'>
          {state === 'loading' && (
            <div className='flex flex-col items-center gap-3'>
              <Loader2 className='text-muted-foreground h-6 w-6 animate-spin' />
              <p className='text-muted-foreground text-sm'>
                {t('Checking the payment code...')}
              </p>
            </div>
          )}

          {state === 'redirect' && (
            <div className='flex flex-col items-center gap-3'>
              <Loader2 className='text-primary h-6 w-6 animate-spin' />
              <p className='text-muted-foreground text-sm'>
                {t('Redirecting to the payment page...')}
              </p>
            </div>
          )}

          {state === 'waiting' && (
            <div className='flex flex-col items-center gap-3'>
              <Loader2 className='text-primary h-6 w-6 animate-spin' />
              <p className='text-sm font-medium'>
                {t(
                  'Please enter the code on your computer to confirm this device.'
                )}
              </p>
              <p className='text-muted-foreground text-xs'>
                {t('This page continues automatically once confirmed.')}
              </p>
              {countdown > 0 && (
                <p className='text-muted-foreground text-xs'>
                  {t('The request expires in {{seconds}} seconds', {
                    seconds: countdown,
                  })}
                </p>
              )}
            </div>
          )}

          {state === 'confirm_required' && (
            <div className='flex flex-col items-center gap-3'>
              <p className='text-sm font-medium'>
                {t('Enter this code on the computer to confirm this device')}
              </p>
              <div className='bg-muted font-mono text-4xl font-bold tracking-[0.35em] tabular-nums'>
                {data.confirm_code ?? '••••••••'}
              </div>
              {countdown > 0 && (
                <p className='text-muted-foreground text-sm'>
                  {t('The code expires in {{seconds}} seconds', {
                    seconds: countdown,
                  })}
                </p>
              )}
              <p className='text-muted-foreground text-xs'>
                {t(
                  'Never share this code. It only approves this payment page.'
                )}
              </p>
            </div>
          )}

          {state === 'expired' && (
            <div className='flex flex-col items-center gap-4'>
              <ShieldAlert className='text-destructive h-10 w-10' />
              <p className='font-medium'>
                {t('This QR code is no longer valid.')}
              </p>
              <p className='text-muted-foreground text-sm'>
                {t('On the computer, click Refresh QR Code and scan again.')}
              </p>
              <div className='flex flex-wrap justify-center gap-2'>
                <Button
                  variant='outline'
                  onClick={() => {
                    redirectedRef.current = false
                    setState('loading')
                    void loadSession()
                  }}
                  className='gap-2'
                >
                  <RefreshCw className='h-4 w-4' />
                  {t('Try again')}
                </Button>
                <Button render={<Link to='/wallet' />}>
                  {t('Start a new payment')}
                </Button>
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  )
}
