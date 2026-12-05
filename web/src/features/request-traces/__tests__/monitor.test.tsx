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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { RequestTraceMonitor } from '..'

let client: QueryClient
let failRequests: boolean
let requestTotal: number
let requestId: string

beforeEach(() => {
  window.localStorage.clear()
  useAuthStore.setState(useAuthStore.getInitialState(), true)
  useAuthStore.getState().auth.setUser({
    id: 7,
    username: 'operator',
    role: 10,
    quota: 1000,
    used_quota: 0,
    request_count: 0,
  })
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  failRequests = false
  requestTotal = 1
  requestId = 'request-demo'
  vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (failRequests) throw new Error('network unavailable')
    if (url === '/api/trace/stats') {
      return {
        data: {
          success: true,
          data: {
            total: 10,
            errors: 1,
            error_rate: 0.1,
            groups_truncated: false,
            models: ['example-model'],
            users: ['operator'],
            tokens: ['Production key'],
            groups: [
              {
                user_id: 7,
                username: 'operator',
                model_name: 'example-model',
                total: 10,
                errors: 1,
                error_rate: 0.1,
              },
            ],
            statuses: [{ status_code: 502, count: 1 }],
          },
        },
      }
    }
    if (url === '/api/trace/requests') {
      return {
        data: {
          success: true,
          data: {
            total: requestTotal,
            items: requestTotal
              ? [
                  {
                    request_id: requestId,
                    started_at: 0,
                    finished_at: 1800000001,
                    platform: 'Example provider',
                    token_name: 'Production key',
                    client_ip: '192.0.2.10',
                    method: 'POST',
                    path: '/v1/chat/completions',
                    response_body: 'Upstream unavailable',
                    user_id: 7,
                    username: 'operator',
                    model_name: 'example-model',
                    status_code: 502,
                    attempt_count: 2,
                  },
                ]
              : [],
          },
        },
      }
    }
    if (url === '/api/trace/detail') {
      return {
        data: {
          success: true,
          data: {
            request: { request_id: 'request-demo', status_code: 502 },
            trace: {
              client_request: {
                headers: {},
                body: '{"model":"example-model"}',
                bytes: 25,
                state: 'complete',
              },
              client_response: {
                headers: {},
                body: '',
                bytes: 70000,
                state: 'truncated',
              },
              attempts_truncated: false,
              attempts: [1, 2].map((number) => ({
                number,
                channel_id: number,
                method: 'POST',
                url: 'https://provider.test/v1/chat/completions',
                status_code: number === 1 ? 429 : 502,
                duration_ms: 10,
                request: { headers: {}, body: '', bytes: 0, state: 'disabled' },
                response: {
                  headers: {},
                  body: '',
                  bytes: 0,
                  state: 'complete',
                },
              })),
            },
          },
        },
      }
    }
    throw new Error(`Unexpected URL: ${url}`)
  })
})

afterEach(() => {
  client.clear()
  vi.restoreAllMocks()
  useAuthStore.setState(useAuthStore.getInitialState(), true)
})

function renderMonitor() {
  return render(
    <QueryClientProvider client={client}>
      <RequestTraceMonitor />
    </QueryClientProvider>
  )
}

describe('Request trace monitor', () => {
  it('ordinary users see an access error without requesting statistics or traces', () => {
    useAuthStore.getState().auth.setUser({
      id: 8,
      username: 'member',
      role: 1,
      quota: 0,
      used_quota: 0,
      request_count: 0,
    })
    renderMonitor()
    expect(
      screen.getByText('Unauthorized, insufficient privileges')
    ).toBeVisible()
    expect(api.post).not.toHaveBeenCalled()
  })

  it('group details request the selected user and model and show status counts', async () => {
    const user = userEvent.setup()
    renderMonitor()
    const groups = screen.getByRole('region', { name: 'Grouped statistics' })
    await user.click(within(groups).getByRole('checkbox', { name: 'Model' }))
    await user.click(
      await within(groups).findByRole('button', { name: 'Details' })
    )
    const dialog = await screen.findByRole('dialog', {
      name: 'HTTP status distribution',
    })
    expect(await within(dialog).findByText('HTTP 502')).toBeVisible()
    expect(api.post).toHaveBeenCalledWith(
      '/api/trace/stats',
      expect.objectContaining({ user_id: 7, model_name: 'example-model' }),
      expect.anything()
    )
  })

  it('group and trace filters leave the time-only overview unchanged', async () => {
    const user = userEvent.setup()
    renderMonitor()
    await screen.findByRole('button', { name: 'request-demo' })
    const traces = screen.getByRole('region', { name: 'Request traces' })
    await user.type(
      within(traces).getByRole('combobox', { name: 'Username' }),
      'operator'
    )
    await user.type(
      within(traces).getByRole('combobox', { name: 'API Key' }),
      'Production key'
    )
    await user.click(within(traces).getByRole('button', { name: 'Search' }))
    await waitFor(() =>
      expect(api.post).toHaveBeenCalledWith(
        '/api/trace/requests',
        expect.objectContaining({
          username: 'operator',
          token_name: 'Production key',
          status_code: 0,
        }),
        expect.anything()
      )
    )
    expect(
      within(screen.getByRole('region', { name: 'Overview' })).getByText('10%')
    ).toBeVisible()
    expect(
      vi
        .mocked(api.post)
        .mock.calls.filter(([url]) => url === '/api/trace/stats')
        .every(([, body]) => (body as { username: string }).username === '')
    ).toBe(true)
  })

  it('searches model options and submits a selected status code', async () => {
    const user = userEvent.setup()
    renderMonitor()
    const traces = screen.getByRole('region', { name: 'Request traces' })
    const model = await within(traces).findByRole('combobox', { name: 'Model' })
    await user.click(model)
    await user.type(model, 'example')
    await user.click(screen.getByRole('option', { name: 'example-model' }))
    await user.click(
      screen.getByRole('combobox', { name: 'Final HTTP status' })
    )
    for (const code of [400, 401, 403, 404, 408, 413, 429]) {
      expect(screen.getByRole('option', { name: String(code) })).toBeVisible()
    }
    await user.click(screen.getByRole('option', { name: '429' }))
    await user.click(screen.getByRole('button', { name: 'Search' }))
    await waitFor(() =>
      expect(api.post).toHaveBeenCalledWith(
        '/api/trace/requests',
        expect.objectContaining({
          model_name: 'example-model',
          status_code: 429,
          page: 1,
        }),
        expect.anything()
      )
    )
    await user.click(model)
    await user.click(screen.getByRole('option', { name: 'All models' }))
    await user.click(
      screen.getByRole('combobox', { name: 'Final HTTP status' })
    )
    await user.click(screen.getByRole('option', { name: 'All status codes' }))
    await user.click(screen.getByRole('button', { name: 'Search' }))
    await waitFor(() =>
      expect(api.post).toHaveBeenCalledWith(
        '/api/trace/requests',
        expect.objectContaining({ model_name: '', status_code: 0 }),
        expect.anything()
      )
    )
  })

  it('shows monitoring columns and sorts the full request list by time', async () => {
    const user = userEvent.setup()
    renderMonitor()
    await screen.findByRole('button', { name: 'request-demo' })
    const table = screen.getAllByRole('table')[1]
    const row = within(table).getByRole('row', { name: /request-demo/ })
    expect(
      within(row).getByText(new Date(1800000001 * 1000).toLocaleString())
    ).toBeVisible()
    for (const name of [
      'User',
      'Platform',
      'Model',
      'Request ID',
      'API Key',
      'Endpoint',
      'Final HTTP status',
      'Upstream attempts',
      'Response',
      'Time',
      'IP',
    ]) {
      expect(
        within(table).getByRole('columnheader', { name: new RegExp(name) })
      ).toBeVisible()
    }
    await user.click(within(table).getByRole('button', { name: /Time/ }))
    await waitFor(() =>
      expect(api.post).toHaveBeenCalledWith(
        '/api/trace/requests',
        expect.objectContaining({ sort_order: 'asc', page: 1 }),
        expect.anything()
      )
    )
  })

  it('shortens long request IDs while opening the full identifier and showing row metadata', async () => {
    requestId = 'request-abcdefghijklmnopqrstuvwxyz0123456789'
    const user = userEvent.setup()
    renderMonitor()
    const request = await screen.findByRole('button', { name: 'request-abcd…' })
    for (const value of [
      'Example provider',
      'Production key',
      '192.0.2.10',
      'POST /v1/chat/completions',
      'Upstream unavailable',
    ]) {
      expect(screen.getByText(value)).toBeVisible()
    }
    await user.click(request)
    await waitFor(() =>
      expect(api.post).toHaveBeenCalledWith(
        '/api/trace/detail',
        { request_id: requestId },
        expect.anything()
      )
    )
  })

  it('opening a request loads ordered upstream attempts and explains unavailable bodies', async () => {
    const user = userEvent.setup()
    renderMonitor()
    await user.click(
      await screen.findByRole('button', { name: 'request-demo' })
    )
    const dialog = await screen.findByRole('dialog', { name: 'Request trace' })
    expect(await within(dialog).findByText('Upstream attempt #1')).toBeVisible()
    expect(within(dialog).getByText('Upstream attempt #2')).toBeVisible()
    expect(within(dialog).getByText('Body exceeds capture limit')).toBeVisible()
    expect(api.post).toHaveBeenCalledWith(
      '/api/trace/detail',
      { request_id: 'request-demo' },
      expect.anything()
    )
    await user.keyboard('{Escape}')
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
  })

  it('switches aggregation dimensions and finds a trace by its request ID', async () => {
    const user = userEvent.setup()
    renderMonitor()
    await user.click(screen.getByRole('checkbox', { name: 'Model' }))
    await user.click(screen.getByRole('checkbox', { name: 'User' }))
    await waitFor(() =>
      expect(api.post).toHaveBeenCalledWith(
        '/api/trace/stats',
        expect.objectContaining({ group_by: 'model' }),
        expect.anything()
      )
    )
    await user.type(
      screen.getByRole('textbox', { name: 'Request ID' }),
      'request-demo'
    )
    await user.click(screen.getByRole('button', { name: 'View' }))
    expect(
      await screen.findByRole('dialog', { name: 'Request trace' })
    ).toBeVisible()
    expect(api.post).toHaveBeenCalledWith(
      '/api/trace/detail',
      { request_id: 'request-demo' },
      expect.anything()
    )
  })

  it('failed requests show a retry action and recover to an empty request list', async () => {
    failRequests = true
    requestTotal = 0
    const user = userEvent.setup()
    renderMonitor()
    const retry = await within(
      screen.getByRole('region', { name: 'Request traces' })
    ).findByRole('button', { name: 'Retry' })
    failRequests = false
    await user.click(retry)
    expect(
      await within(
        screen.getByRole('region', { name: 'Request traces' })
      ).findByText('No Data')
    ).toBeVisible()
    expect(screen.getByRole('button', { name: 'Next' })).toBeDisabled()
  })
})
