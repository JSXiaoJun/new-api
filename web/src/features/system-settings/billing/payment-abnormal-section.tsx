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
import { useForm, type Resolver } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { z } from 'zod'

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
import { Switch } from '@/components/ui/switch'

import {
  SettingsForm,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useUpdateOption } from '../hooks/use-update-option'
import { PaymentAbnormalReleases } from './payment-abnormal-releases'
import { PaymentAbnormalUsers } from './payment-abnormal-users'
import {
  PaymentPayerBanSection,
  type PaymentPayerBanValues,
} from './payment-payer-ban'

// Must match operation_setting.MaxEpayOrderLimit* on the server.
const MAX_WINDOW_MINUTES = 1440
const MAX_UNPAID_ORDERS = 100

const schema = z.object({
  enabled: z.boolean(),
  windowMinutes: z.coerce
    .number()
    .int('The window must be between 1 and 1440 minutes')
    .min(1, 'The window must be between 1 and 1440 minutes')
    .max(MAX_WINDOW_MINUTES, 'The window must be between 1 and 1440 minutes'),
  maxUnpaid: z.coerce
    .number()
    .int('The maximum number of unpaid orders must be between 1 and 100')
    .min(1, 'The maximum number of unpaid orders must be between 1 and 100')
    .max(
      MAX_UNPAID_ORDERS,
      'The maximum number of unpaid orders must be between 1 and 100'
    ),
})

export type PaymentAbnormalValues = z.infer<typeof schema>

// The window and threshold are saved before the switch so turning the limit
// on never applies values the administrator has not saved yet.
const FIELDS: Array<{ name: keyof PaymentAbnormalValues; key: string }> = [
  {
    name: 'windowMinutes',
    key: 'payment_setting.epay_order_limit_window_minutes',
  },
  { name: 'maxUnpaid', key: 'payment_setting.epay_order_limit_max_unpaid' },
  { name: 'enabled', key: 'payment_setting.epay_order_limit_enabled' },
]

export function PaymentAbnormalSection(props: {
  defaultValues: PaymentAbnormalValues
  payerBanDefaults: PaymentPayerBanValues
}) {
  const { t } = useTranslation()
  const updateOption = useUpdateOption()
  const form = useForm<PaymentAbnormalValues>({
    resolver: zodResolver(schema) as unknown as Resolver<PaymentAbnormalValues>,
    defaultValues: props.defaultValues,
  })
  const { isDirty, isSubmitting, dirtyFields } = form.formState
  const isSaving = updateOption.isPending || isSubmitting

  async function onSubmit(values: PaymentAbnormalValues) {
    const changed = FIELDS.filter((item) => dirtyFields[item.name])
    if (changed.length === 0) {
      toast.info(t('No changes to save'))
      return
    }
    for (const item of changed) {
      try {
        await updateOption.mutateAsync({
          key: item.key,
          value: String(values[item.name]),
        })
      } catch {
        return
      }
      form.resetField(item.name, { defaultValue: values[item.name] })
    }
  }

  return (
    <SettingsSection title={t('Payment Abnormality Management')}>
      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)} autoComplete='off'>
          <SettingsPageFormActions
            onSave={form.handleSubmit(onSubmit)}
            isSaving={isSaving}
            isSaveDisabled={!isDirty}
            saveLabel='Save order limit settings'
          />
          <p className='text-muted-foreground text-sm'>
            {t(
              'Only counts Epay WeChat Pay and Alipay orders that were never paid (pending, expired, cancelled or failed). Other Epay methods, USDT, Stripe, Creem, Waffo and subscriptions are not limited. The limit lifts by itself once older orders leave the window.'
            )}
          </p>
          <FormField
            control={form.control}
            name='enabled'
            render={({ field }) => (
              <SettingsSwitchItem>
                <SettingsSwitchContent>
                  <FormLabel>
                    {t('Limit unpaid WeChat Pay and Alipay orders')}
                  </FormLabel>
                  <FormDescription>
                    {t(
                      'When on, users who reach the maximum number of unpaid orders in the window cannot create new WeChat Pay or Alipay orders.'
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
              name='windowMinutes'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Window (minutes)')}</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={1}
                      max={MAX_WINDOW_MINUTES}
                      step={1}
                      {...field}
                    />
                  </FormControl>
                  <FormDescription>
                    {t('Orders created within this many minutes are counted.')}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='maxUnpaid'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Maximum unpaid orders')}</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={1}
                      max={MAX_UNPAID_ORDERS}
                      step={1}
                      {...field}
                    />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'New orders are refused once this many unpaid orders are in the window.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
          </div>
        </SettingsForm>
      </Form>
      <PaymentAbnormalUsers />
      <PaymentAbnormalReleases />
      <PaymentPayerBanSection defaultValues={props.payerBanDefaults} />
    </SettingsSection>
  )
}
