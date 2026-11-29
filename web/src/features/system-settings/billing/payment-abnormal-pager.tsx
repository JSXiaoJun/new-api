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
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

/**
 * Previous/next paging for the two server-paged lists of this section, the
 * same controls as the USDT deposit admin list.
 */
export function PagePager(props: {
  page: number
  total: number
  pageSize: number
  onPageChange: (page: number) => void
}) {
  const { t } = useTranslation()
  const lastPage = Math.max(Math.ceil(props.total / props.pageSize), 1)
  if (lastPage <= 1) return null
  return (
    <div className='flex items-center justify-end gap-2'>
      <span className='text-muted-foreground text-xs'>
        {props.page} / {lastPage}
      </span>
      <Button
        size='sm'
        variant='outline'
        disabled={props.page <= 1}
        onClick={() => props.onPageChange(props.page - 1)}
      >
        {t('Previous page')}
      </Button>
      <Button
        size='sm'
        variant='outline'
        disabled={props.page >= lastPage}
        onClick={() => props.onPageChange(props.page + 1)}
      >
        {t('Next page')}
      </Button>
    </div>
  )
}
