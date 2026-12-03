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
import type { ChannelOtherSettings } from '../types'
import { parseChannelOtherSettings } from './channel-utils'

/** Longest channel read time the backend accepts, in seconds. */
export const MAX_CLIENT_DISCONNECT_SECONDS = 86400

export type ClientDisconnectSettings = {
  /** The channel sets its own value instead of following the global switch. */
  configured: boolean
  /** Whether this channel keeps reading the upstream after a disconnect. */
  keepReading: boolean
  /** Read time after a disconnect; 0 follows the global limit. */
  maxSeconds: number
}

/**
 * Reads the channel-level disconnect policy. A channel without the field
 * follows the global abnormal billing switch, which the caller passes in.
 */
export function readClientDisconnectSettings(
  settingsStr: string | null | undefined,
  globalKeepReading: boolean
): ClientDisconnectSettings {
  const settings = parseChannelOtherSettings(settingsStr)
  if (typeof settings.continue_after_client_disconnect !== 'boolean') {
    return { configured: false, keepReading: globalKeepReading, maxSeconds: 0 }
  }
  return {
    configured: true,
    keepReading: settings.continue_after_client_disconnect,
    maxSeconds: clampClientDisconnectSeconds(
      settings.client_disconnect_max_seconds
    ),
  }
}

/** Keeps a read time inside the range the backend accepts; 0 means global. */
export function clampClientDisconnectSeconds(value: unknown): number {
  const seconds = Number(value)
  if (!Number.isFinite(seconds) || seconds <= 0) {
    return 0
  }
  return Math.min(Math.floor(seconds), MAX_CLIENT_DISCONNECT_SECONDS)
}

/**
 * Writes the channel-level disconnect policy into the settings JSON, keeping
 * every other field. `configured: false` removes the override so the channel
 * follows the global switch again; a read time is only kept while the channel
 * keeps reading.
 */
export function writeClientDisconnectSettings(
  settingsStr: string | null | undefined,
  settings: ClientDisconnectSettings
): string {
  const parsed: ChannelOtherSettings = parseChannelOtherSettings(settingsStr)
  if (settings.configured) {
    parsed.continue_after_client_disconnect = settings.keepReading
  } else {
    delete parsed.continue_after_client_disconnect
  }
  const maxSeconds = clampClientDisconnectSeconds(settings.maxSeconds)
  if (settings.configured && settings.keepReading && maxSeconds > 0) {
    parsed.client_disconnect_max_seconds = maxSeconds
  } else {
    delete parsed.client_disconnect_max_seconds
  }
  return JSON.stringify(parsed)
}
