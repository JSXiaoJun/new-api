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
import { CheckCircle2, Clock } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { Button } from '@/components/ui/button'

// The Epay gateway appends its trade_status to the return URL. That query is not
// verified here, so it only picks the wording: the balance is credited by the
// asynchronous callback and the gateway order query, never by this page.
function paymentSucceeded(tradeStatus: string | undefined): boolean {
  const status = tradeStatus?.trim().toUpperCase()
  return status === 'TRADE_SUCCESS' || status === 'TRADE_FINISHED'
}

/**
 * The page the payer's phone returns to after finishing an Epay payment. It is
 * anonymous and mobile-first: the phone that scanned the QR code is usually not
 * signed in, and it must not land on a page that requires an account.
 */
export function PaymentResultPage(props: { tradeStatus?: string }) {
  const { t } = useTranslation()
  const succeeded = paymentSucceeded(props.tradeStatus)

  return (
    <div className='bg-background flex min-h-dvh items-center justify-center px-4 py-8'>
      <div className='w-full max-w-md'>
        <EmptyState
          bordered
          icon={succeeded ? CheckCircle2 : Clock}
          title={
            succeeded
              ? t('Payment successful')
              : t('Payment is being processed')
          }
          description={
            succeeded
              ? t(
                  'Your balance is credited automatically once the payment is confirmed.'
                )
              : t(
                  'Check your wallet in a moment; the balance updates automatically.'
                )
          }
          action={
            <Button variant='outline' render={<Link to='/wallet' />}>
              {t('Go to wallet')}
            </Button>
          }
        />
      </div>
    </div>
  )
}
