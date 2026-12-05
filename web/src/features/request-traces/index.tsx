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
import { useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { TimeRangePicker } from '@/components/time-range-picker'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { ComboboxInput } from '@/components/ui/combobox-input'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  getTraceRequests,
  getTraceStats,
  type TraceFilter,
  type TraceStats,
} from './api'
import { StatusDistribution } from './status-distribution'
import { TraceDetailDialog } from './trace-detail'

// Role-gate the component before mounting query hooks; the API independently
// authenticates every request and never relies on this display check.
export function RequestTraceMonitor() {
  const role = useAuthStore((state) => state.auth.user?.role ?? 0)
  const { t } = useTranslation()
  if (role < ROLE.ADMIN) {
    return <ErrorState title={t('Unauthorized, insufficient privileges')} />
  }
  return <TraceMonitorContent />
}

function TraceMonitorContent() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [filter, setFilter] = useState<TraceFilter>(() => {
    const end = Math.floor(Date.now() / 1000) + 1
    return {
      start_timestamp: end - 86400,
      end_timestamp: end,
      user_id: 0,
      model_name: '',
      status_code: 0,
      page: 1,
      page_size: 20,
      sort_order: 'desc',
    }
  })
  const [selectedId, setSelectedId] = useState('')
  const [groupBy, setGroupBy] = useState<'user' | 'model' | 'user_model'>(
    'user'
  )
  const [groupUser, setGroupUser] = useState('')
  const [groupModel, setGroupModel] = useState('')
  const [groupDetail, setGroupDetail] = useState<
    TraceStats['groups'][number] | null
  >(null)
  const [timeRange, setTimeRange] = useState(() => ({
    start_timestamp: filter.start_timestamp,
    end_timestamp: filter.end_timestamp,
  }))
  const [statusCode, setStatusCode] = useState('0')
  const [modelName, setModelName] = useState('')
  const [username, setUsername] = useState('')
  const [tokenName, setTokenName] = useState('')
  const [requestRange, setRequestRange] = useState(timeRange)
  const summaryFilter = {
    ...filter,
    ...timeRange,
    user_id: 0,
    username: '',
    token_name: '',
    model_name: '',
    status_code: 0,
    group_by: 'user' as const,
  }
  const stats = useQuery({
    queryKey: ['request-trace-summary', timeRange],
    queryFn: ({ signal }) => getTraceStats(summaryFilter, signal),
    retry: false,
  })
  const groupFilter = {
    ...summaryFilter,
    username: groupUser,
    model_name: groupModel,
    group_by: groupBy,
  }
  const groups = useQuery({
    queryKey: [
      'request-trace-groups',
      timeRange,
      groupUser,
      groupModel,
      groupBy,
    ],
    queryFn: ({ signal }) => getTraceStats(groupFilter, signal),
    retry: false,
  })
  const distribution = useQuery({
    queryKey: [
      'request-trace-distribution',
      timeRange,
      groupBy,
      groupDetail,
      groupUser,
      groupModel,
    ],
    queryFn: ({ signal }) =>
      getTraceStats(
        {
          ...summaryFilter,
          user_id: groupBy !== 'model' ? (groupDetail?.user_id ?? 0) : 0,
          model_name:
            groupBy !== 'user' ? (groupDetail?.model_name ?? '') : groupModel,
          username: groupBy === 'model' ? groupUser : '',
        },
        signal
      ),
    enabled: groupDetail !== null,
    retry: false,
  })
  const requests = useQuery({
    queryKey: ['request-traces', filter],
    queryFn: ({ signal }) => getTraceRequests(filter, signal),
    retry: false,
  })

  function applyFilters(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setFilter({
      ...requestRange,
      user_id: 0,
      username,
      token_name: tokenName,
      model_name: modelName,
      sort_order: filter.sort_order,
      status_code: Number(statusCode),
      page: 1,
      page_size: 20,
    })
  }

  return (
    <div className='space-y-4'>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Final HTTP errors are counted once per request. Status filtering only affects the request list. Traces are retained for 30 days; bodies may be redacted or unavailable.'
        )}
      </p>

      <section
        aria-label={t('Overview')}
        className='space-y-4 rounded-lg border p-4'
      >
        <h3 className='font-semibold'>{t('Overview')}</h3>
        <TimeRangePicker value={timeRange} onChange={setTimeRange} />
        {stats.isPending && <LoadingState />}
        {stats.isError && (
          <ErrorState
            onRetry={() => {
              void stats.refetch()
            }}
          />
        )}
        {stats.data && !stats.isError && (
          <dl className='grid grid-cols-1 gap-3 sm:grid-cols-3'>
            <div className='rounded-md border p-4'>
              <dt>{t('Total requests')}</dt>
              <dd className='text-2xl font-semibold'>
                {formatNumber(stats.data.total, locale)}
              </dd>
            </div>
            <div className='rounded-md border p-4'>
              <dt>{t('Final errors')}</dt>
              <dd className='text-2xl font-semibold'>
                {formatNumber(stats.data.errors, locale)}
              </dd>
            </div>
            <div className='rounded-md border p-4'>
              <dt>{t('Final error rate')}</dt>
              <dd className='text-2xl font-semibold'>
                {formatNumber(stats.data.error_rate * 100, locale)}%
              </dd>
            </div>
          </dl>
        )}
      </section>
      <section
        aria-label={t('Grouped statistics')}
        className='space-y-4 rounded-lg border p-4'
      >
        <h3 className='font-semibold'>{t('Grouped statistics')}</h3>
        <div className='grid gap-3 sm:grid-cols-2'>
          <div>
            <Label htmlFor='group-user'>{t('Username')}</Label>
            <ComboboxInput
              id='group-user'
              value={groupUser}
              onValueChange={(value) => {
                setGroupUser(value)
                setGroupDetail(null)
              }}
              allowCustomValue
              options={[
                { value: '', label: t('All users') },
                ...(stats.data?.users ?? []).map((value) => ({
                  value,
                  label: value,
                })),
              ]}
            />
          </div>
          <div>
            <Label htmlFor='group-model'>{t('Model')}</Label>
            <ComboboxInput
              id='group-model'
              value={groupModel}
              onValueChange={(value) => {
                setGroupModel(value)
                setGroupDetail(null)
              }}
              options={[
                { value: '', label: t('All models') },
                ...(stats.data?.models ?? []).map((value) => ({
                  value,
                  label: value,
                })),
              ]}
            />
          </div>
        </div>
        <fieldset className='flex gap-4'>
          <legend>{t('Group by')}</legend>
          <Label>
            <Checkbox
              checked={groupBy !== 'model'}
              disabled={groupBy === 'user'}
              onCheckedChange={(checked) => {
                setGroupBy(checked ? 'user_model' : 'model')
                setGroupDetail(null)
              }}
            />
            {t('User')}
          </Label>
          <Label>
            <Checkbox
              checked={groupBy !== 'user'}
              disabled={groupBy === 'model'}
              onCheckedChange={(checked) => {
                setGroupBy(checked ? 'user_model' : 'user')
                setGroupDetail(null)
              }}
            />
            {t('Model')}
          </Label>
        </fieldset>
        {groups.isPending && <LoadingState />}
        {groups.isError && (
          <ErrorState
            onRetry={() => {
              void groups.refetch()
            }}
          />
        )}
        {groups.data?.groups_truncated && (
          <p role='status'>
            {t(
              'Only the first 500 user/model groups are shown. Narrow the filters to see more.'
            )}
          </p>
        )}
        {groups.data && !groups.isError && (
          <StaticDataTable
            data={groups.data.groups}
            getRowKey={(row) => `${row.user_id}:${row.model_name}`}
            emptyContent={<EmptyState />}
            columns={[
              ...(groupBy !== 'model'
                ? [
                    {
                      id: 'user',
                      header: t('User'),
                      cell: (row: TraceStats['groups'][number]) =>
                        row.username || row.user_id,
                    },
                  ]
                : []),
              ...(groupBy !== 'user'
                ? [
                    {
                      id: 'model',
                      header: t('Model'),
                      cell: (row: TraceStats['groups'][number]) =>
                        row.model_name || '—',
                    },
                  ]
                : []),
              {
                id: 'total',
                header: t('Total requests'),
                cell: (row) => formatNumber(row.total, locale),
              },
              {
                id: 'errors',
                header: t('Final errors'),
                cell: (row) => formatNumber(row.errors, locale),
              },
              {
                id: 'rate',
                header: t('Final error rate'),
                cell: (row) => `${formatNumber(row.error_rate * 100, locale)}%`,
              },
              {
                id: 'details',
                header: t('Details'),
                cell: (row) => (
                  <Button variant='outline' onClick={() => setGroupDetail(row)}>
                    {t('Details')}
                  </Button>
                ),
              },
            ]}
          />
        )}
      </section>
      <section
        aria-label={t('Request traces')}
        className='space-y-4 rounded-lg border p-4'
      >
        <h3 className='font-semibold'>{t('Request traces')}</h3>
        <form
          onSubmit={applyFilters}
          className='grid gap-3 sm:grid-cols-2 lg:grid-cols-3'
        >
          <div className='sm:col-span-2 lg:col-span-3'>
            <TimeRangePicker value={requestRange} onChange={setRequestRange} />
          </div>
          <div className='space-y-1'>
            <Label htmlFor='trace-user'>{t('Username')}</Label>
            <ComboboxInput
              id='trace-user'
              value={username}
              onValueChange={setUsername}
              allowCustomValue
              options={[
                { value: '', label: t('All users') },
                ...(stats.data?.users ?? []).map((value) => ({
                  value,
                  label: value,
                })),
              ]}
            />
          </div>
          <div className='space-y-1'>
            <Label htmlFor='trace-token'>{t('API Key')}</Label>
            <ComboboxInput
              id='trace-token'
              value={tokenName}
              onValueChange={setTokenName}
              allowCustomValue
              options={[
                { value: '', label: t('All API keys') },
                ...(stats.data?.tokens ?? []).map((value) => ({
                  value,
                  label: value,
                })),
              ]}
            />
          </div>
          <div className='space-y-1'>
            <Label htmlFor='trace-model'>{t('Model')}</Label>
            <ComboboxInput
              id='trace-model'
              value={modelName}
              onValueChange={setModelName}
              placeholder={t('All models')}
              options={[
                { value: '', label: t('All models') },
                ...(stats.data?.models ?? []).map((model) => ({
                  value: model,
                  label: model,
                })),
              ]}
            />
          </div>
          <div className='space-y-1'>
            <Label htmlFor='trace-status'>{t('Final HTTP status')}</Label>
            <ComboboxInput
              id='trace-status'
              value={statusCode}
              onValueChange={setStatusCode}
              options={[
                { value: '0', label: t('All status codes') },
                ...[
                  ...new Set([
                    400,
                    401,
                    403,
                    404,
                    408,
                    413,
                    429,
                    ...(stats.data?.statuses.map(
                      (status) => status.status_code
                    ) ?? []),
                  ]),
                ]
                  .sort((a, b) => a - b)
                  .map((code) => ({
                    value: String(code),
                    label: String(code),
                  })),
              ]}
            />
          </div>
          <Button
            type='submit'
            className='self-end'
            disabled={stats.isFetching || requests.isFetching}
          >
            {t('Search')}
          </Button>
        </form>
        {requests.isPending && <LoadingState />}
        {requests.isError && (
          <ErrorState
            onRetry={() => {
              void requests.refetch()
            }}
          />
        )}
        <form
          className='flex items-end gap-2'
          onSubmit={(event) => {
            event.preventDefault()
            const value = String(
              new FormData(event.currentTarget).get('request_id')
            ).trim()
            if (value) {
              setSelectedId(value)
            }
          }}
        >
          <div className='flex-1 space-y-1'>
            <Label htmlFor='trace-request-id'>{t('Request ID')}</Label>
            <Input
              id='trace-request-id'
              name='request_id'
              maxLength={64}
              required
            />
          </div>
          <Button type='submit'>{t('View')}</Button>
        </form>
        {requests.data && !requests.isError && (
          <>
            <h3 className='font-semibold'>{t('Request traces')}</h3>
            <StaticDataTable
              tableClassName='min-w-[1200px]'
              data={requests.data.items}
              getRowKey={(row) => row.request_id}
              emptyContent={<EmptyState />}
              columns={[
                {
                  id: 'user',
                  header: t('User'),
                  cell: (row) => row.username || row.user_id,
                },
                {
                  id: 'platform',
                  header: t('Platform'),
                  cell: (row) => row.platform || '—',
                },
                {
                  id: 'model',
                  header: t('Model'),
                  cell: (row) => row.model_name || '—',
                },
                {
                  id: 'id',
                  header: t('Request ID'),
                  cell: (row) => (
                    <Button
                      variant='link'
                      className='max-w-36 px-0 font-mono'
                      onClick={() => setSelectedId(row.request_id)}
                    >
                      <span className='truncate'>
                        {row.request_id.length > 16
                          ? `${row.request_id.slice(0, 12)}…`
                          : row.request_id}
                      </span>
                    </Button>
                  ),
                },
                {
                  id: 'token',
                  header: t('API Key'),
                  cell: (row) => row.token_name || '—',
                },
                {
                  id: 'endpoint',
                  header: t('Endpoint'),
                  cell: (row) => (row.path ? `${row.method} ${row.path}` : '—'),
                },
                {
                  id: 'status',
                  header: t('Final HTTP status'),
                  cell: (row) => row.status_code,
                },
                {
                  id: 'attempts',
                  header: t('Upstream attempts'),
                  cell: (row) => formatNumber(row.attempt_count, locale),
                },
                {
                  id: 'response',
                  header: t('Response'),
                  cell: (row) => (
                    <Button
                      variant='link'
                      className='max-w-64 px-0'
                      onClick={() => setSelectedId(row.request_id)}
                    >
                      <span className='truncate'>
                        {row.response_body || '—'}
                      </span>
                    </Button>
                  ),
                },
                {
                  id: 'time',
                  header: (
                    <Button
                      variant='ghost'
                      onClick={() =>
                        setFilter((previous) => ({
                          ...previous,
                          page: 1,
                          sort_order:
                            previous.sort_order === 'asc' ? 'desc' : 'asc',
                        }))
                      }
                    >
                      {t('Time')} {filter.sort_order === 'asc' ? '↑' : '↓'}
                    </Button>
                  ),
                  cell: (row) => {
                    const timestamp = row.started_at || row.finished_at
                    return timestamp
                      ? new Date(timestamp * 1000).toLocaleString(locale)
                      : '—'
                  },
                },
                {
                  id: 'ip',
                  header: t('IP'),
                  cell: (row) => row.client_ip || '—',
                },
              ]}
            />
            <div className='flex items-center justify-end gap-3'>
              <Button
                variant='outline'
                disabled={filter.page <= 1 || requests.isFetching}
                onClick={() => {
                  setFilter((previous) => ({
                    ...previous,
                    page: previous.page - 1,
                  }))
                }}
              >
                {t('Previous')}
              </Button>
              <span>{formatNumber(filter.page, locale)}</span>
              <Button
                variant='outline'
                disabled={
                  filter.page * filter.page_size >= requests.data.total ||
                  requests.isFetching
                }
                onClick={() => {
                  setFilter((previous) => ({
                    ...previous,
                    page: previous.page + 1,
                  }))
                }}
              >
                {t('Next')}
              </Button>
            </div>
          </>
        )}
      </section>
      {groupDetail && (
        <Dialog
          open
          onOpenChange={(open) => {
            if (!open) setGroupDetail(null)
          }}
          title={t('HTTP status distribution')}
          description={[
            groupBy !== 'model'
              ? groupDetail.username || String(groupDetail.user_id)
              : '',
            groupBy !== 'user' ? groupDetail.model_name : '',
          ]
            .filter(Boolean)
            .join(' · ')}
        >
          {distribution.isPending && <LoadingState />}
          {distribution.isError && (
            <ErrorState
              onRetry={() => {
                void distribution.refetch()
              }}
            />
          )}
          {distribution.data && !distribution.isError && (
            <StatusDistribution statuses={distribution.data.statuses} />
          )}
        </Dialog>
      )}
      {selectedId && (
        <TraceDetailDialog
          requestId={selectedId}
          onClose={() => {
            setSelectedId('')
          }}
        />
      )}
    </div>
  )
}
