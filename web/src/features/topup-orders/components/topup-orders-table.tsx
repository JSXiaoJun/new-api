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
import type {
  ColumnFiltersState,
  OnChangeFn,
  PaginationState,
} from '@tanstack/react-table'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { DataTablePage, useDataTable } from '@/components/data-table'
import { Input } from '@/components/ui/input'
import { useMediaQuery } from '@/hooks'
import { useDebounce } from '@/hooks/use-debounce'

import { getTopUpOrders } from '../api'
import type { TopUpOrder } from '../types'
import { ExportTopUpOrdersDialog } from './export-topup-orders-dialog'
import { useTopUpOrdersColumns } from './topup-orders-columns'

/** Payment methods the order list can be narrowed to, as stored on orders. */
const PAYMENT_METHOD_FILTER_OPTIONS = [
  { label: 'Alipay', value: 'alipay' },
  { label: 'WeChat Pay', value: 'wxpay' },
  { label: 'USDT', value: 'usdt' },
]

export function TopUpOrdersTable() {
  const { t } = useTranslation()
  const columns = useTopUpOrdersColumns()
  const isMobile = useMediaQuery('(max-width: 640px)')
  const [globalFilter, setGlobalFilter] = useState('')
  const [userIdFilter, setUserIdFilter] = useState('')
  const [txHashFilter, setTxHashFilter] = useState('')
  const userId = userIdFilter.trim()
  const isUserIdValid =
    userId === '' ||
    (/^\d+$/.test(userId) &&
      Number.isSafeInteger(Number(userId)) &&
      Number(userId) > 0)
  const [pagination, setPagination] = useState<PaginationState>({
    pageIndex: 0,
    pageSize: isMobile ? 10 : 20,
  })
  const debouncedUserIdFilter = useDebounce(userId, 300)
  const debouncedTxHashFilter = useDebounce(txHashFilter.trim(), 300)
  const [columnFilters, setColumnFilters] = useState<ColumnFiltersState>([])
  const paymentMethodFilter = columnFilters.find(
    (filter) => filter.id === 'payment_channel'
  )?.value as string[] | undefined
  const paymentMethod = paymentMethodFilter?.[0] ?? ''

  const onGlobalFilterChange: OnChangeFn<string> = (updater) => {
    setGlobalFilter((current) =>
      typeof updater === 'function' ? updater(current) : updater
    )
    setPagination((current) => ({ ...current, pageIndex: 0 }))
  }

  const onColumnFiltersChange: OnChangeFn<ColumnFiltersState> = (updater) => {
    setColumnFilters((current) =>
      typeof updater === 'function' ? updater(current) : updater
    )
    setPagination((current) => ({ ...current, pageIndex: 0 }))
  }

  const { data, isLoading, isFetching } = useQuery({
    queryKey: [
      'topup-orders',
      pagination.pageIndex + 1,
      pagination.pageSize,
      globalFilter,
      debouncedUserIdFilter,
      paymentMethod,
      debouncedTxHashFilter,
    ],
    enabled: isUserIdValid,
    queryFn: async () => {
      const result = await getTopUpOrders({
        p: pagination.pageIndex + 1,
        page_size: pagination.pageSize,
        keyword: globalFilter,
        user_id:
          debouncedUserIdFilter === ''
            ? undefined
            : Number(debouncedUserIdFilter),
        payment_method: paymentMethod || undefined,
        tx_hash: debouncedTxHashFilter || undefined,
      })
      if (!result.success) {
        toast.error(result.message || t('Failed to load recharge orders'))
        return { items: [], total: 0 }
      }
      return {
        items: result.data?.items ?? [],
        total: result.data?.total ?? 0,
      }
    },
    placeholderData: (previousData) =>
      isUserIdValid ? previousData : undefined,
  })

  const orders = isUserIdValid ? (data?.items ?? []) : []
  const totalCount = isUserIdValid ? (data?.total ?? 0) : 0

  const { table } = useDataTable<TopUpOrder>({
    data: orders,
    columns,
    globalFilter,
    columnFilters,
    pagination,
    onGlobalFilterChange,
    onColumnFiltersChange,
    onPaginationChange: setPagination,
    manualFiltering: true,
    manualPagination: true,
    totalCount,
  })

  return (
    <DataTablePage
      table={table}
      columns={columns}
      isLoading={isLoading}
      isFetching={isFetching}
      emptyTitle={t('No recharge orders found')}
      emptyDescription={t('No recharge orders are available.')}
      skeletonKeyPrefix='topup-orders-skeleton'
      applyHeaderSize
      toolbarProps={{
        searchPlaceholder: t('Search by order number...'),
        searchDebounceMs: 500,
        additionalSearch: (
          <>
            <div className='w-full sm:w-[180px]'>
              <Input
                aria-label={t('User ID')}
                aria-invalid={!isUserIdValid}
                aria-describedby={
                  isUserIdValid ? undefined : 'topup-user-id-error'
                }
                inputMode='numeric'
                placeholder={t('Search by user ID...')}
                value={userIdFilter}
                onChange={(event) => {
                  setUserIdFilter(event.target.value)
                  setPagination((current) => ({ ...current, pageIndex: 0 }))
                }}
                className='w-full'
              />
              {!isUserIdValid && (
                <p
                  id='topup-user-id-error'
                  role='alert'
                  className='text-destructive mt-1 text-xs'
                >
                  {t('Enter a valid user ID')}
                </p>
              )}
            </div>
            <div className='w-full sm:w-[220px]'>
              <Input
                aria-label={t('Blockchain Transaction ID')}
                placeholder={t('Search by transaction ID...')}
                value={txHashFilter}
                onChange={(event) => {
                  setTxHashFilter(event.target.value)
                  setPagination((current) => ({ ...current, pageIndex: 0 }))
                }}
                className='w-full font-mono'
              />
            </div>
          </>
        ),
        filters: [
          {
            columnId: 'payment_channel',
            title: t('Payment Method'),
            options: PAYMENT_METHOD_FILTER_OPTIONS,
            singleSelect: true,
          },
        ],
        preActions: (
          <ExportTopUpOrdersDialog
            keyword={globalFilter}
            paymentMethod={paymentMethod || undefined}
            userId={
              userId === '' || !isUserIdValid ? undefined : Number(userId)
            }
            txHash={txHashFilter.trim() || undefined}
            disabled={!isUserIdValid}
          />
        ),
        hasAdditionalFilters: userIdFilter !== '' || txHashFilter !== '',
        onReset: () => {
          setUserIdFilter('')
          setTxHashFilter('')
          setPagination((current) => ({ ...current, pageIndex: 0 }))
        },
      }}
    />
  )
}
