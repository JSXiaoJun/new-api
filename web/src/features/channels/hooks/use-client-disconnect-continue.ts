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

import { getGlobalClientDisconnectContinue } from '../api'
import { channelsQueryKeys } from '../lib/channel-actions'

/**
 * The global abnormal billing switch a channel without its own client
 * disconnect setting follows. Reads as on while loading, matching the backend
 * default.
 */
export function useGlobalClientDisconnectContinue(): boolean {
  const { data } = useQuery({
    queryKey: channelsQueryKeys.globalClientDisconnectContinue(),
    queryFn: getGlobalClientDisconnectContinue,
    staleTime: 60 * 1000,
  })
  return data ?? true
}
