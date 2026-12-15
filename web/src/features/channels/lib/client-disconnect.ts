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

/**
 * How a channel bills a request whose client disconnects:
 * - `continue`: keep reading and bill the actual usage, for every request;
 * - `newapi`: a stream stops and bills what it produced, while a non-stream
 *   request is cancelled and refunded;
 * - `sub2api`: keep reading and bill the actual usage, for every request, and
 *   leave a response the upstream breaks off without output uncharged.
 */
export type ClientDisconnectMode = 'continue' | 'newapi' | 'sub2api'

export const CLIENT_DISCONNECT_MODES: ClientDisconnectMode[] = [
  'continue',
  'newapi',
  'sub2api',
]

/** i18n keys for the compact mode labels shared by the list and menus. */
export const CLIENT_DISCONNECT_LABELS: Record<ClientDisconnectMode, string> = {
  continue: 'Read on',
  newapi: 'Like new-api',
  sub2api: 'Like Sub2API',
}

export type ClientDisconnectSettings = {
  /** The channel sets its own mode instead of following the global default. */
  configured: boolean
  /**
   * The channel's own mode, or the global mode it follows. Undefined when the
   * channel follows a global mode that has not been read yet.
   */
  mode?: ClientDisconnectMode
  /** Read time after a disconnect; 0 follows the global limit. */
  maxSeconds: number
}

export function isClientDisconnectMode(
  value: unknown
): value is ClientDisconnectMode {
  return (
    typeof value === 'string' &&
    CLIENT_DISCONNECT_MODES.includes(value as ClientDisconnectMode)
  )
}

/**
 * Reads the channel-level disconnect mode. A channel without one follows the
 * global default; the legacy boolean maps to the mode it stood for.
 */
export function readClientDisconnectSettings(
  settingsStr: string | null | undefined,
  globalMode?: ClientDisconnectMode
): ClientDisconnectSettings {
  const settings = parseChannelOtherSettings(settingsStr)
  const maxSeconds = clampClientDisconnectSeconds(
    settings.client_disconnect_max_seconds
  )
  if (isClientDisconnectMode(settings.client_disconnect_mode)) {
    return {
      configured: true,
      mode: settings.client_disconnect_mode,
      maxSeconds,
    }
  }
  if (typeof settings.continue_after_client_disconnect === 'boolean') {
    return {
      configured: true,
      mode: settings.continue_after_client_disconnect ? 'continue' : 'newapi',
      maxSeconds,
    }
  }
  return { configured: false, mode: globalMode, maxSeconds: 0 }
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
 * Writes the channel-level disconnect mode into the settings JSON, keeping
 * every other field. `configured: false` removes the override so the channel
 * follows the global default again; the legacy boolean is cleared.
 */
export function writeClientDisconnectSettings(
  settingsStr: string | null | undefined,
  settings: ClientDisconnectSettings
): string {
  const parsed: ChannelOtherSettings = parseChannelOtherSettings(settingsStr)
  delete parsed.continue_after_client_disconnect
  if (settings.configured && settings.mode) {
    parsed.client_disconnect_mode = settings.mode
  } else {
    delete parsed.client_disconnect_mode
  }
  const maxSeconds = clampClientDisconnectSeconds(settings.maxSeconds)
  if (settings.configured && maxSeconds > 0) {
    parsed.client_disconnect_max_seconds = maxSeconds
  } else {
    delete parsed.client_disconnect_max_seconds
  }
  return JSON.stringify(parsed)
}
