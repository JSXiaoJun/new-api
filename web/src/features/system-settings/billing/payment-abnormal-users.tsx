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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import {
  StaticDataTable,
  type StaticDataTableColumn,
} from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { formatTimestampToDate } from '@/lib/format'

import {
  listEpayOrderLimitedUsers,
  PAY_LIMIT_QUERY_KEYS,
  releaseEpayOrderLimit,
  type EpayOrderLimitedUser,
} from './payment-abnormal-api'
import { PagePager } from './payment-abnormal-pager'

const PAGE_SIZE = 20
const MAX_NOTE_LENGTH = 200

/** Users currently limited by unpaid WeChat/Alipay orders, with release. */
export function PaymentAbnormalUsers() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [keywordInput, setKeywordInput] = useState('')
  const [keyword, setKeyword] = useState('')
  const [page, setPage] = useState(1)
  const [releasing, setReleasing] = useState<EpayOrderLimitedUser | null>(null)
  const [note, setNote] = useState('')

  const query = useQuery({
    queryKey: PAY_LIMIT_QUERY_KEYS.users(keyword, page),
    queryFn: () => listEpayOrderLimitedUsers(keyword, page, PAGE_SIZE),
  })
  const release = useMutation({
    mutationFn: (user: EpayOrderLimitedUser) =>
      releaseEpayOrderLimit(user.user_id, note.trim()),
    onSuccess: () => {
      toast.success(t('Order limit lifted'))
      setReleasing(null)
      setNote('')
      void queryClient.invalidateQueries({
        queryKey: PAY_LIMIT_QUERY_KEYS.all,
      })
    },
  })

  const items = query.data?.items ?? []
  const columns: StaticDataTableColumn<EpayOrderLimitedUser>[] = [
    { id: 'user_id', header: t('User ID'), cell: (row) => row.user_id },
    { id: 'username', header: t('Username'), cell: (row) => row.username },
    {
      id: 'display_name',
      header: t('Display Name'),
      cell: (row) => row.display_name || '-',
    },
    {
      id: 'unpaid_count',
      header: t('Unpaid orders in window'),
      cell: (row) => row.unpaid_count,
    },
    {
      id: 'last_order_at',
      header: t('Latest order'),
      cell: (row) => formatTimestampToDate(row.last_order_at),
    },
    {
      id: 'release_at',
      header: t('Lifts automatically at'),
      cell: (row) => formatTimestampToDate(row.release_at),
    },
    {
      id: 'status',
      header: t('Status'),
      cell: (row) =>
        row.released ? (
          <Badge variant='secondary'>{t('Lifted manually')}</Badge>
        ) : (
          <Badge variant='destructive'>{t('Limited')}</Badge>
        ),
    },
    {
      id: 'actions',
      header: t('Actions'),
      cell: (row) =>
        row.released ? null : (
          <Button
            size='sm'
            variant='outline'
            onClick={() => {
              setNote('')
              setReleasing(row)
            }}
            aria-label={t('Lift the limit for {{user}}', {
              user: row.username,
            })}
          >
            {t('Lift limit')}
          </Button>
        ),
    },
  ]

  return (
    <div className='flex flex-col gap-3'>
      <h4 className='text-sm font-semibold'>{t('Limited users')}</h4>
      <form
        className='flex flex-col gap-2 sm:flex-row'
        onSubmit={(event) => {
          event.preventDefault()
          setPage(1)
          setKeyword(keywordInput.trim())
        }}
      >
        <Input
          value={keywordInput}
          onChange={(event) => setKeywordInput(event.target.value)}
          placeholder={t('Search by username or user ID')}
          aria-label={t('Search by username or user ID')}
          className='sm:max-w-72'
        />
        <Button type='submit' variant='outline'>
          {t('Search')}
        </Button>
      </form>
      <StaticDataTable
        columns={columns}
        data={items}
        getRowKey={(row) => row.user_id}
        empty={!query.isLoading && items.length === 0}
        emptyContent={
          <EmptyState
            title={t('No limited users')}
            description={t(
              'Users appear here when their unpaid WeChat Pay and Alipay orders reach the limit.'
            )}
          />
        }
      />
      <PagePager
        page={page}
        total={query.data?.total ?? 0}
        pageSize={PAGE_SIZE}
        onPageChange={setPage}
      />
      <ConfirmDialog
        open={releasing !== null}
        onOpenChange={(open) => {
          if (!open) setReleasing(null)
        }}
        title={t('Lift the order limit?')}
        desc={t(
          'User {{user}} can create WeChat Pay and Alipay orders again. Only orders created after now count toward the limit.',
          { user: releasing?.username ?? '' }
        )}
        confirmText={t('Lift limit')}
        handleConfirm={() => {
          if (releasing) release.mutate(releasing)
        }}
        isLoading={release.isPending}
      >
        <div className='flex flex-col gap-2'>
          <Label htmlFor='pay-limit-release-note'>{t('Note')}</Label>
          <Textarea
            id='pay-limit-release-note'
            value={note}
            maxLength={MAX_NOTE_LENGTH}
            onChange={(event) => setNote(event.target.value)}
            placeholder={t('Optional, up to {{max}} characters', {
              max: MAX_NOTE_LENGTH,
            })}
          />
        </div>
      </ConfirmDialog>
    </div>
  )
}
