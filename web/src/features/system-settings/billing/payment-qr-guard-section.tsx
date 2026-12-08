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

// Must match operation_setting.Min/MaxEpayQR* on the server.
const MIN_TTL_SECONDS = 10
const MAX_TTL_SECONDS = 600
const MIN_MAX_REFRESH = 1
const MAX_MAX_REFRESH = 100

const schema = z.object({
  enabled: z.boolean(),
  ttlSeconds: z.coerce
    .number()
    .int('The QR refresh interval must be between 10 and 600 seconds')
    .min(
      MIN_TTL_SECONDS,
      'The QR refresh interval must be between 10 and 600 seconds'
    )
    .max(
      MAX_TTL_SECONDS,
      'The QR refresh interval must be between 10 and 600 seconds'
    ),
  autoRefresh: z.boolean(),
  confirmEnabled: z.boolean(),
  maxRefresh: z.coerce
    .number()
    .int('The maximum QR refreshes must be between 1 and 100')
    .min(MIN_MAX_REFRESH, 'The maximum QR refreshes must be between 1 and 100')
    .max(MAX_MAX_REFRESH, 'The maximum QR refreshes must be between 1 and 100'),
})

export type PaymentQRGuardValues = z.infer<typeof schema>

// Settings are saved before the switch so turning the guard on never applies
// values the administrator has not saved yet.
const FIELDS: Array<{ name: keyof PaymentQRGuardValues; key: string }> = [
  { name: 'ttlSeconds', key: 'payment_setting.epay_qr_ttl_seconds' },
  { name: 'maxRefresh', key: 'payment_setting.epay_qr_max_refresh' },
  { name: 'autoRefresh', key: 'payment_setting.epay_qr_auto_refresh' },
  { name: 'confirmEnabled', key: 'payment_setting.epay_qr_confirm_enabled' },
  { name: 'enabled', key: 'payment_setting.epay_qr_guard_enabled' },
]

export function PaymentQRGuardSection(props: {
  defaultValues: PaymentQRGuardValues
  payMethodsEnabled: { wxpay: boolean; alipay: boolean }
}) {
  const { t } = useTranslation()
  const updateOption = useUpdateOption()
  const form = useForm<PaymentQRGuardValues>({
    resolver: zodResolver(schema) as unknown as Resolver<PaymentQRGuardValues>,
    defaultValues: props.defaultValues,
  })
  const { isDirty, isSubmitting, dirtyFields } = form.formState
  const isSaving = updateOption.isPending || isSubmitting
  const bothEnabled =
    props.payMethodsEnabled.wxpay && props.payMethodsEnabled.alipay
  const neitherEnabled =
    !props.payMethodsEnabled.wxpay && !props.payMethodsEnabled.alipay

  async function onSubmit(values: PaymentQRGuardValues) {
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

  let statusHint = t('QR code protection is active for WeChat Pay and Alipay.')
  if (neitherEnabled) {
    statusHint = t(
      'Neither WeChat Pay nor Alipay is enabled, so QR code protection has no effect.'
    )
  } else if (!bothEnabled) {
    statusHint = t(
      'Only one of WeChat Pay and Alipay is enabled; QR code protection applies to that one only.'
    )
  }

  return (
    <SettingsSection title={t('QR Code Expiry Protection')}>
      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)} autoComplete='off'>
          <SettingsPageFormActions
            onSave={form.handleSubmit(onSubmit)}
            isSaving={isSaving}
            isSaveDisabled={!isDirty}
            saveLabel='Save QR code settings'
          />
          <p className='text-muted-foreground text-sm'>{statusHint}</p>
          <p className='text-muted-foreground text-sm'>
            {t(
              'When on, the WeChat and Alipay QR codes point at this site instead of the payment gateway. Each code stops working after the refresh interval, and the payment dialog replaces it automatically. The order itself stays payable for its full lifetime.'
            )}
          </p>
          <FormField
            control={form.control}
            name='enabled'
            render={({ field }) => (
              <SettingsSwitchItem>
                <SettingsSwitchContent>
                  <FormLabel>{t('Enable QR code expiry protection')}</FormLabel>
                  <FormDescription>
                    {t(
                      'Off restores the previous behavior: the QR code contains the payment gateway link directly.'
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
              name='ttlSeconds'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('QR refresh interval (seconds)')}</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={MIN_TTL_SECONDS}
                      max={MAX_TTL_SECONDS}
                      step={1}
                      {...field}
                    />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'How long one QR code works before it is replaced. Between 10 and 600 seconds; it does not change how long the order stays payable.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='maxRefresh'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Maximum QR refreshes per order')}</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={MIN_MAX_REFRESH}
                      max={MAX_MAX_REFRESH}
                      step={1}
                      {...field}
                    />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'Refreshing stops at this many codes; the user must cancel and start a new order.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
          </div>
          <FormField
            control={form.control}
            name='autoRefresh'
            render={({ field }) => (
              <SettingsSwitchItem>
                <SettingsSwitchContent>
                  <FormLabel>
                    {t('Refresh the QR code automatically')}
                  </FormLabel>
                  <FormDescription>
                    {t(
                      'When off, the dialog greys out the expired code and waits for the user to click Refresh.'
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
          <FormField
            control={form.control}
            name='confirmEnabled'
            render={({ field }) => (
              <SettingsSwitchItem>
                <SettingsSwitchContent>
                  <FormLabel>{t('Allow eight-digit confirmation')}</FormLabel>
                  <FormDescription>
                    {t(
                      'A device that opens an expired or already-used code shows an eight-digit code; the signed-in computer approves it. Turning this off simply shows the code as expired.'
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
        </SettingsForm>
      </Form>
    </SettingsSection>
  )
}
