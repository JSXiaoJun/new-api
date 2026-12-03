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

import { getGlobalClientDisconnectEnabled } from '../api'
import { channelsQueryKeys } from '../lib/channel-actions'
import type { ClientDisconnectMode } from '../lib/client-disconnect'

/**
 * The mode a channel without its own setting follows. The global switch on
 * means "continue"; off means official new-api alignment. Undefined while the
 * setting is loading or could not be read, so callers show the channel as
 * following the global default instead of naming a mode that may not apply.
 */
export function useGlobalClientDisconnectMode():
  | ClientDisconnectMode
  | undefined {
  const { data } = useQuery({
    queryKey: channelsQueryKeys.globalClientDisconnectMode(),
    queryFn: getGlobalClientDisconnectEnabled,
    staleTime: 60 * 1000,
  })
  if (data === true) return 'continue'
  if (data === false) return 'newapi'
  return undefined
}
