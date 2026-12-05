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
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

export type TraceFilter = {
  start_timestamp: number
  end_timestamp: number
  user_id: number
  username?: string
  token_name?: string
  model_name: string
  status_code: number
  page: number
  page_size: number
  sort_order?: 'asc' | 'desc'
  group_by?: 'user' | 'model' | 'user_model'
}

export type TraceRequest = {
  request_id: string
  started_at: number
  finished_at: number
  user_id: number
  username: string
  model_name: string
  status_code: number
  attempt_count: number
  duration_ms: number
  platform: string
  token_name: string
  client_ip: string
  method: string
  path: string
  response_body: string
  response_state: string
}

export type Snapshot = {
  headers: Record<string, string[]>
  body: string
  bytes: number
  state: string
}

export type TraceDetail = {
  request: TraceRequest
  trace: {
    client_request: Snapshot
    client_response: Snapshot
    attempts_truncated: boolean
    attempts: {
      number: number
      channel_id: number
      method: string
      url: string
      status_code: number
      duration_ms: number
      error?: string
      request: Snapshot
      response: Snapshot
    }[]
  }
}

export type TraceStats = {
  total: number
  errors: number
  error_rate: number
  models: string[]
  users: string[]
  tokens: string[]
  groups_truncated: boolean
  groups: {
    user_id: number
    username: string
    model_name: string
    total: number
    errors: number
    error_rate: number
  }[]
  statuses: { status_code: number; count: number }[]
}

export async function getTraceStats(filter: TraceFilter, signal?: AbortSignal) {
  const res = await api.post<{ success: boolean; data: TraceStats }>(
    '/api/trace/stats',
    filter,
    { signal }
  )
  return requireServerSuccess(res.data).data
}

export async function getTraceRequests(
  filter: TraceFilter,
  signal?: AbortSignal
) {
  const res = await api.post<{
    success: boolean
    data: { items: TraceRequest[]; total: number }
  }>('/api/trace/requests', filter, { signal })
  return requireServerSuccess(res.data).data
}

export async function getTraceDetail(requestId: string, signal?: AbortSignal) {
  const res = await api.post<{ success: boolean; data: TraceDetail }>(
    '/api/trace/detail',
    { request_id: requestId },
    { signal }
  )
  return requireServerSuccess(res.data).data
}
