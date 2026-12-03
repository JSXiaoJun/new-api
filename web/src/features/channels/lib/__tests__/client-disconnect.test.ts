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
  test('a channel without a mode follows the global default', () => {
    expect(readClientDisconnectSettings('{}', 'continue')).toEqual({
      configured: false,
      mode: 'continue',
      maxSeconds: 0,
    })
    expect(readClientDisconnectSettings('{}', 'newapi')).toEqual({
      configured: false,
      mode: 'newapi',
      maxSeconds: 0,
    })
  })

  test('an unconfigured channel has no mode until the global setting loads', () => {
    expect(readClientDisconnectSettings('{}')).toEqual({
      configured: false,
      mode: undefined,
      maxSeconds: 0,
    })
  })

  test('an explicit mode wins over the global default', () => {
    expect(
      readClientDisconnectSettings(
        JSON.stringify({
          client_disconnect_mode: 'sub2api',
          client_disconnect_max_seconds: 60,
        }),
        'continue'
      )
    ).toEqual({ configured: true, mode: 'sub2api', maxSeconds: 60 })
  })

  test('the legacy boolean maps to the mode it stood for', () => {
    expect(
      readClientDisconnectSettings(
        JSON.stringify({ continue_after_client_disconnect: true }),
        'newapi'
      )
    ).toEqual({ configured: true, mode: 'continue', maxSeconds: 0 })
    expect(
      readClientDisconnectSettings(
        JSON.stringify({ continue_after_client_disconnect: false }),
        'continue'
      )
    ).toEqual({ configured: true, mode: 'newapi', maxSeconds: 0 })
  })

  test('writing the mode keeps every other setting and clears the legacy field', () => {
    const written = writeClientDisconnectSettings(
      JSON.stringify({
        vertex_key_type: 'json',
        continue_after_client_disconnect: true,
      }),
      { configured: true, mode: 'sub2api', maxSeconds: 120 }
    )
    expect(JSON.parse(written)).toEqual({
      vertex_key_type: 'json',
      client_disconnect_mode: 'sub2api',
      client_disconnect_max_seconds: 120,
    })
  })

  test('following the global default removes the override', () => {
    const written = writeClientDisconnectSettings(
      JSON.stringify({
        client_disconnect_mode: 'newapi',
        client_disconnect_max_seconds: 60,
      }),
      { configured: false, mode: 'continue', maxSeconds: 60 }
    )
    expect(JSON.parse(written)).toEqual({})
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
    expect(CHANNEL_FORM_DEFAULT_VALUES.client_disconnect_mode).toBe('continue')
    expect(CHANNEL_FORM_DEFAULT_VALUES.client_disconnect_configured).toBe(true)
    const payload = transformFormDataToCreatePayload(
      CHANNEL_FORM_DEFAULT_VALUES
    )
    expect(JSON.parse(payload.channel.settings ?? '{}')).toMatchObject({
      client_disconnect_mode: 'continue',
    })
  })

  test('a historical channel shows the global mode but keeps following it', () => {
    const defaults = transformChannelToFormDefaults(
      channelWithSettings({}),
      'newapi'
    )
    expect(defaults.client_disconnect_mode).toBe('newapi')
    expect(defaults.client_disconnect_configured).toBe(false)

    // Saving without touching the setting keeps the channel unconfigured.
    const payload = transformFormDataToUpdatePayload(defaults, 7)
    expect(JSON.parse(payload.settings ?? '{}')).not.toHaveProperty(
      'client_disconnect_mode'
    )
  })

  test('choosing a mode writes an explicit value with its read time', () => {
    const defaults = transformChannelToFormDefaults(channelWithSettings({}))
    const payload = transformFormDataToUpdatePayload(
      {
        ...defaults,
        client_disconnect_mode: 'sub2api',
        client_disconnect_configured: true,
        client_disconnect_max_seconds: 60,
      },
      7
    )
    expect(JSON.parse(payload.settings ?? '{}')).toMatchObject({
      client_disconnect_mode: 'sub2api',
      client_disconnect_max_seconds: 60,
    })
  })

  test('the official new-api mode keeps its read time for non-stream requests', () => {
    const defaults = transformChannelToFormDefaults(
      channelWithSettings({ client_disconnect_mode: 'sub2api' })
    )
    const payload = transformFormDataToUpdatePayload(
      {
        ...defaults,
        client_disconnect_mode: 'newapi',
        client_disconnect_max_seconds: 90,
      },
      7
    )
    expect(JSON.parse(payload.settings ?? '{}')).toMatchObject({
      client_disconnect_mode: 'newapi',
      client_disconnect_max_seconds: 90,
    })
  })
})
