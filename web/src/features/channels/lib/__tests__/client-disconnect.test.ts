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
import { describe, expect, test } from 'vitest'

import { channelSchema } from '../../types'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  transformChannelToFormDefaults,
  transformFormDataToCreatePayload,
  transformFormDataToUpdatePayload,
} from '../channel-form'
import {
  MAX_CLIENT_DISCONNECT_SECONDS,
  clampClientDisconnectSeconds,
  readClientDisconnectSettings,
  writeClientDisconnectSettings,
} from '../client-disconnect'

function channelWithSettings(settings: Record<string, unknown>) {
  return channelSchema.parse({
    id: 7,
    name: 'disconnect-channel',
    type: 1,
    key: '',
    status: 1,
    created_time: 0,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    settings: JSON.stringify(settings),
  })
}

describe('client disconnect settings', () => {
  test('a channel without the field follows the global switch', () => {
    expect(readClientDisconnectSettings('{}', true)).toEqual({
      configured: false,
      keepReading: true,
      maxSeconds: 0,
    })
    expect(readClientDisconnectSettings('{}', false)).toEqual({
      configured: false,
      keepReading: false,
      maxSeconds: 0,
    })
  })

  test('an explicit value wins over the global switch', () => {
    expect(
      readClientDisconnectSettings(
        JSON.stringify({
          continue_after_client_disconnect: false,
          client_disconnect_max_seconds: 60,
        }),
        true
      )
    ).toEqual({ configured: true, keepReading: false, maxSeconds: 60 })
  })

  test('writing the policy keeps every other setting', () => {
    const written = writeClientDisconnectSettings(
      JSON.stringify({
        vertex_key_type: 'json',
        continue_after_client_disconnect: false,
      }),
      { configured: true, keepReading: true, maxSeconds: 120 }
    )
    expect(JSON.parse(written)).toEqual({
      vertex_key_type: 'json',
      continue_after_client_disconnect: true,
      client_disconnect_max_seconds: 120,
    })
  })

  test('following the global switch removes the override and read time', () => {
    const written = writeClientDisconnectSettings(
      JSON.stringify({
        continue_after_client_disconnect: true,
        client_disconnect_max_seconds: 60,
      }),
      { configured: false, keepReading: true, maxSeconds: 60 }
    )
    expect(JSON.parse(written)).toEqual({})
  })

  test('a stopped channel keeps no read time', () => {
    const written = writeClientDisconnectSettings(
      JSON.stringify({ client_disconnect_max_seconds: 60 }),
      { configured: true, keepReading: false, maxSeconds: 60 }
    )
    expect(JSON.parse(written)).toEqual({
      continue_after_client_disconnect: false,
    })
  })

  test('the read time is clamped to the accepted range', () => {
    expect(clampClientDisconnectSeconds(0)).toBe(0)
    expect(clampClientDisconnectSeconds(-5)).toBe(0)
    expect(clampClientDisconnectSeconds(3600)).toBe(3600)
    expect(
      clampClientDisconnectSeconds(MAX_CLIENT_DISCONNECT_SECONDS + 1)
    ).toBe(MAX_CLIENT_DISCONNECT_SECONDS)
  })
})

describe('client disconnect form values', () => {
  test('a new channel keeps reading by default', () => {
    expect(CHANNEL_FORM_DEFAULT_VALUES.continue_after_client_disconnect).toBe(
      true
    )
    expect(CHANNEL_FORM_DEFAULT_VALUES.client_disconnect_configured).toBe(true)
    const payload = transformFormDataToCreatePayload(
      CHANNEL_FORM_DEFAULT_VALUES
    )
    expect(JSON.parse(payload.channel.settings ?? '{}')).toMatchObject({
      continue_after_client_disconnect: true,
    })
  })

  test('a historical channel shows the global value but keeps following it', () => {
    const defaults = transformChannelToFormDefaults(
      channelWithSettings({}),
      false
    )
    expect(defaults.continue_after_client_disconnect).toBe(false)
    expect(defaults.client_disconnect_configured).toBe(false)

    // Saving without touching the switch keeps the channel unconfigured.
    const payload = transformFormDataToUpdatePayload(defaults, 7)
    expect(JSON.parse(payload.settings ?? '{}')).not.toHaveProperty(
      'continue_after_client_disconnect'
    )
  })

  test('editing the switch writes an explicit value', () => {
    const defaults = transformChannelToFormDefaults(
      channelWithSettings({}),
      false
    )
    const payload = transformFormDataToUpdatePayload(
      {
        ...defaults,
        continue_after_client_disconnect: true,
        client_disconnect_configured: true,
        client_disconnect_max_seconds: 60,
      },
      7
    )
    expect(JSON.parse(payload.settings ?? '{}')).toMatchObject({
      continue_after_client_disconnect: true,
      client_disconnect_max_seconds: 60,
    })
  })

  test('turning the switch off drops the read time from the saved settings', () => {
    const defaults = transformChannelToFormDefaults(
      channelWithSettings({
        continue_after_client_disconnect: true,
        client_disconnect_max_seconds: 60,
      })
    )
    const payload = transformFormDataToUpdatePayload(
      { ...defaults, continue_after_client_disconnect: false },
      7
    )
    const settings = JSON.parse(payload.settings ?? '{}')
    expect(settings.continue_after_client_disconnect).toBe(false)
    expect(settings).not.toHaveProperty('client_disconnect_max_seconds')
  })
})
