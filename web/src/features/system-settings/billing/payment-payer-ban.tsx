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
import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useForm, type Resolver } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { z } from 'zod'

import { ConfirmDialog } from '@/components/confirm-dialog'
import {
  StaticDataTable,
  type StaticDataTableColumn,
} from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { formatTimestampToDate } from '@/lib/format'

import {
  SettingsForm,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { useUpdateOption } from '../hooks/use-update-option'
import {
  liftEpayPayerBan,
  listEpayPayerBanLifts,
  listEpayPayerBannedUsers,
  PAYER_BAN_QUERY_KEYS,
  type EpayPayerBanLift,
  type EpayPayerBannedUser,
} from './payment-abnormal-api'
import { PagePager } from './payment-abnormal-pager'

const PAGE_SIZE = 20
const MAX_NOTE_LENGTH = 200
const MAX_MESSAGE_LENGTH = 200
// Must match operation_setting.MaxEpayPayerBan* on the server.
const MAX_PAYERS = 50
const MAX_WINDOW_DAYS = 365
const CHANNELS = ['wxpay', 'alipay'] as const

const schema = z.object({
  enabled: z.boolean(),
  maxPayers: z.coerce
    .number()
    .int('The payer limit must be between 1 and 50')
    .min(1, 'The payer limit must be between 1 and 50')
    .max(MAX_PAYERS, 'The payer limit must be between 1 and 50'),
  windowDays: z.coerce
    .number()
    .int('The window must be between 0 and 365 days')
    .min(0, 'The window must be between 0 and 365 days')
    .max(MAX_WINDOW_DAYS, 'The window must be between 0 and 365 days'),
  message: z
    .string()
    .max(MAX_MESSAGE_LENGTH, 'The message cannot exceed 200 characters'),
  channels: z
    .array(z.enum(CHANNELS))
    .min(1, 'Select at least one payment method'),
})

export type PaymentPayerBanValues = z.infer<typeof schema>

// Values are saved before the switch so turning the rule on never applies
// limits the administrator has not saved yet.
const FIELDS: Array<{ name: keyof PaymentPayerBanValues; key: string }> = [
  { name: 'maxPayers', key: 'payment_setting.epay_payer_ban_max_payers' },
  { name: 'windowDays', key: 'payment_setting.epay_payer_ban_window_days' },
  { name: 'message', key: 'payment_setting.epay_payer_ban_message' },
  { name: 'channels', key: 'payment_setting.epay_payer_ban_channels' },
  { name: 'enabled', key: 'payment_setting.epay_payer_ban_enabled' },
]

function encodeOptionValue(
  value: PaymentPayerBanValues[keyof PaymentPayerBanValues]
) {
  if (Array.isArray(value)) return JSON.stringify(value)
  return String(value)
}

/**
 * Suspends an account once WeChat/Alipay payments for it come from more
 * distinct payer accounts than allowed, lists active suspensions with the lift
 * action, and keeps the lift history.
 */
export function PaymentPayerBanSection(props: {
  defaultValues: PaymentPayerBanValues
}) {
  const { t } = useTranslation()
  const updateOption = useUpdateOption()
  const form = useForm<PaymentPayerBanValues>({
    resolver: zodResolver(schema) as unknown as Resolver<PaymentPayerBanValues>,
    defaultValues: props.defaultValues,
  })
  const { isDirty, isSubmitting, dirtyFields } = form.formState
  const isSaving = updateOption.isPending || isSubmitting

  async function onSubmit(values: PaymentPayerBanValues) {
    const changed = FIELDS.filter((item) => dirtyFields[item.name])
    if (changed.length === 0) {
      toast.info(t('No changes to save'))
      return
    }
    for (const item of changed) {
      try {
        await updateOption.mutateAsync({
          key: item.key,
          value: encodeOptionValue(values[item.name]),
        })
      } catch {
        return
      }
      form.resetField(item.name, { defaultValue: values[item.name] })
    }
  }

  return (
    <>
      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)} autoComplete='off'>
          <SettingsPageFormActions
            onSave={form.handleSubmit(onSubmit)}
            isSaving={isSaving}
            isSaveDisabled={!isDirty}
            saveLabel='Save payer ban settings'
          />
          <p className='text-muted-foreground text-sm'>
            {t(
              'One account should be funded by its owner. When payments for one account come from more different payer accounts than the limit, the account is suspended until an administrator lifts it.'
            )}
          </p>
          <FormField
            control={form.control}
            name='enabled'
            render={({ field }) => (
              <SettingsSwitchItem>
                <SettingsSwitchContent>
                  <FormLabel>
                    {t('Suspend accounts funded by too many payers')}
                  </FormLabel>
                  <FormDescription>
                    {t(
                      'When on, the count runs after each successful payment; an account over the limit is disabled and cannot sign in until lifted.'
                    )}
                  </FormDescription>
                </SettingsSwitchContent>
                <FormControl>
                  <Switch
                    checked={field.value}
                    onCheckedChange={field.onChange}
                    disabled={isSaving}
                  />
                </FormControl>
              </SettingsSwitchItem>
            )}
          />
          <div className='grid gap-6 sm:grid-cols-2'>
            <FormField
              control={form.control}
              name='maxPayers'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Maximum different payers')}</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={1}
                      max={MAX_PAYERS}
                      step={1}
                      {...field}
                    />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'The next payment from a new payer suspends the account once this many distinct payers are reached.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='windowDays'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Window (days)')}</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={0}
                      max={MAX_WINDOW_DAYS}
                      step={1}
                      {...field}
                    />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'Payments made within this many days count. Use 0 to count all payments since the last lift.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
          </div>
          <FormField
            control={form.control}
            name='channels'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Payment methods counted')}</FormLabel>
                <div className='flex flex-wrap gap-4'>
                  {CHANNELS.map((channel) => (
                    <label
                      key={channel}
                      className='flex items-center gap-2 text-sm'
                    >
                      <Checkbox
                        checked={field.value.includes(channel)}
                        disabled={isSaving}
                        onCheckedChange={(checked) => {
                          if (checked) {
                            field.onChange([...field.value, channel])
                          } else {
                            field.onChange(
                              field.value.filter((item) => item !== channel)
                            )
                          }
                        }}
                      />
                      {channel === 'wxpay' ? t('WeChat Pay') : t('Alipay')}
                    </label>
                  ))}
                </div>
                <FormDescription>
                  {t(
                    'Only WeChat Pay and Alipay report the payer account, so only these can be counted.'
                  )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
          <FormField
            control={form.control}
            name='message'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Message shown to suspended users')}</FormLabel>
                <FormControl>
                  <Textarea
                    maxLength={MAX_MESSAGE_LENGTH}
                    placeholder={t(
                      'Leave empty to use the default message. Up to {{max}} characters.',
                      { max: MAX_MESSAGE_LENGTH }
                    )}
                    {...field}
                  />
                </FormControl>
                <FormDescription>
                  {t(
                    'Shown after the user signs in with the correct password. Do not include reasons that would help someone avoid the rule.'
                  )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
        </SettingsForm>
      </Form>
      <PayerBanUsers />
      <PayerBanLifts />
    </>
  )
}

/** Accounts currently suspended by the payer rule, with the lift action. */
function PayerBanUsers() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [searchInput, setSearchInput] = useState('')
  const [keyword, setKeyword] = useState('')
  const [page, setPage] = useState(1)
  const [lifting, setLifting] = useState<EpayPayerBannedUser | null>(null)
  const [note, setNote] = useState('')

  const query = useQuery({
    queryKey: PAYER_BAN_QUERY_KEYS.users(keyword, page),
    queryFn: () => listEpayPayerBannedUsers(keyword, page, PAGE_SIZE),
  })
  const lift = useMutation({
    mutationFn: (user: EpayPayerBannedUser) =>
      liftEpayPayerBan(user.user_id, note.trim()),
    onSuccess: () => {
      toast.success(t('Payer ban lifted'))
      setLifting(null)
      setNote('')
      void queryClient.invalidateQueries({
        queryKey: PAYER_BAN_QUERY_KEYS.all,
      })
    },
  })

  const items = query.data?.items ?? []
  const columns: StaticDataTableColumn<EpayPayerBannedUser>[] = [
    { id: 'user_id', header: t('User ID'), cell: (row) => row.user_id },
    { id: 'username', header: t('Username'), cell: (row) => row.username },
    {
      id: 'display_name',
      header: t('Display Name'),
      cell: (row) => row.display_name || '-',
    },
    {
      id: 'payment_method',
      header: t('Payment method'),
      cell: (row) =>
        row.payment_method === 'alipay' ? t('Alipay') : t('WeChat Pay'),
    },
    {
      id: 'payer_count',
      header: t('Different payers'),
      cell: (row) => row.payer_count,
    },
    {
      id: 'banned_at',
      header: t('Suspended at'),
      cell: (row) => formatTimestampToDate(row.banned_at),
    },
    {
      id: 'last_paid_at',
      header: t('Latest payment'),
      cell: (row) => formatTimestampToDate(row.last_paid_at),
    },
    {
      id: 'actions',
      header: t('Actions'),
      cell: (row) => (
        <Button
          size='sm'
          variant='outline'
          onClick={() => {
            setNote('')
            setLifting(row)
          }}
          aria-label={t('Lift the suspension for {{user}}', {
            user: row.username,
          })}
        >
          {t('Lift suspension')}
        </Button>
      ),
    },
  ]

  return (
    <div className='flex flex-col gap-3'>
      <h4 className='text-sm font-semibold'>{t('Suspended users')}</h4>
      <form
        className='flex flex-col gap-2 sm:flex-row'
        onSubmit={(event) => {
          event.preventDefault()
          setPage(1)
          setKeyword(searchInput.trim())
        }}
      >
        <Input
          value={searchInput}
          onChange={(event) => setSearchInput(event.target.value)}
          placeholder={t('Search suspended users by username or user ID')}
          aria-label={t('Search suspended users by username or user ID')}
          className='sm:max-w-72'
        />
        <Button
          type='submit'
          variant='outline'
          aria-label={t('Search suspended users')}
        >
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
            title={t('No suspended users')}
            description={t(
              'Accounts appear here when their payments come from too many different payer accounts.'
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
        open={lifting !== null}
        onOpenChange={(open) => {
          if (!open) setLifting(null)
        }}
        title={t('Lift the payer suspension?')}
        desc={t(
          'User {{user}} gets back the account status they had before the suspension. Only payments made after now count toward the limit again.',
          { user: lifting?.username ?? '' }
        )}
        confirmText={t('Lift suspension')}
        handleConfirm={() => {
          if (lifting) lift.mutate(lifting)
        }}
        isLoading={lift.isPending}
      >
        <div className='flex flex-col gap-2'>
          <Label htmlFor='payer-ban-lift-note'>{t('Note')}</Label>
          <Textarea
            id='payer-ban-lift-note'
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

/** Administrator lifts of payer suspensions, newest first. */
function PayerBanLifts() {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const query = useQuery({
    queryKey: PAYER_BAN_QUERY_KEYS.lifts(page),
    queryFn: () => listEpayPayerBanLifts(page, PAGE_SIZE),
  })
  const items = query.data?.items ?? []
  const columns: StaticDataTableColumn<EpayPayerBanLift>[] = [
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
      id: 'banned_at',
      header: t('Suspended at'),
      cell: (row) => formatTimestampToDate(row.banned_at),
    },
    {
      id: 'lifted_at',
      header: t('Lifted at'),
      cell: (row) => formatTimestampToDate(row.lifted_at),
    },
    {
      id: 'payer_count',
      header: t('Different payers'),
      cell: (row) => row.payer_count,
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
        emptyContent={<EmptyState title={t('No payer ban lift records yet')} />}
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
