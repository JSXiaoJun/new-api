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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  StaticDataTable,
  type StaticDataTableColumn,
} from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { formatTimestampToDate } from '@/lib/format'

import {
  listTopUpLimitReleases,
  PAY_LIMIT_QUERY_KEYS,
  type TopUpLimitRelease,
} from './payment-abnormal-api'
import { PagePager } from './payment-abnormal-pager'

const PAGE_SIZE = 20

/** Administrator releases of the WeChat/Alipay order limit, newest first. */
export function PaymentAbnormalReleases() {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const query = useQuery({
    queryKey: PAY_LIMIT_QUERY_KEYS.releases(page),
    queryFn: () => listTopUpLimitReleases(page, PAGE_SIZE),
  })
  const items = query.data?.items ?? []
  const columns: StaticDataTableColumn<TopUpLimitRelease>[] = [
    {
      id: 'user',
      header: t('User'),
      cell: (row) => `${row.username || '-'} (${row.user_id})`,
    },
    {
      id: 'operator',
      header: t('Operator'),
      cell: (row) => row.operator_username || row.operator_id,
    },
    {
      id: 'released_at',
      header: t('Lifted at'),
      cell: (row) => formatTimestampToDate(row.released_at),
    },
    {
      id: 'order_count',
      header: t('Unpaid orders when lifted'),
      cell: (row) => row.order_count_at_release,
    },
    {
      id: 'note',
      header: t('Note'),
      cell: (row) => row.note || '-',
      cellClassName: 'max-w-64 whitespace-normal break-words',
    },
  ]
  return (
    <div className='flex flex-col gap-3'>
      <h4 className='text-sm font-semibold'>{t('Lift history')}</h4>
      <StaticDataTable
        columns={columns}
        data={items}
        getRowKey={(row) => row.id}
        empty={!query.isLoading && items.length === 0}
        emptyContent={<EmptyState title={t('No lift records yet')} />}
      />
      <PagePager
        page={page}
        total={query.data?.total ?? 0}
        pageSize={PAGE_SIZE}
        onPageChange={setPage}
      />
    </div>
  )
}
