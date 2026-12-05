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
import { useTranslation } from 'react-i18next'

import { CodeBlock } from '@/components/ai-elements/code-block'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import { getTraceDetail, type Snapshot } from './api'

function TraceSnapshot(props: { title: string; snapshot: Snapshot }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  return (
    <section className='min-w-0 space-y-2 rounded-md border p-3'>
      <div className='flex items-center justify-between gap-2'>
        <h4 className='text-sm font-medium'>{props.title}</h4>
      </div>
      <p className='text-muted-foreground text-xs'>
        {t('Observed bytes')}: {formatNumber(props.snapshot.bytes, locale)}
      </p>
      {props.snapshot.state !== 'complete' && (
        <p role='status' className='text-sm'>
          {props.snapshot.state === 'disabled' && t('Body capture disabled')}
          {props.snapshot.state === 'truncated' &&
            t('Body exceeds capture limit')}
          {props.snapshot.state === 'unsupported' &&
            t('Unsupported body format')}
          {props.snapshot.state === 'incomplete' &&
            t('Incomplete body capture')}
        </p>
      )}
      <CodeBlock
        code={JSON.stringify(props.snapshot.headers, null, 2)}
        language='json'
        collapsedLines={3}
        showToolbar
      />
      {props.snapshot.body && (
        <CodeBlock
          code={props.snapshot.body}
          language='plaintext'
          collapsedLines={10}
          showToolbar
        />
      )}
    </section>
  )
}

export function TraceDetailDialog(props: {
  requestId: string
  onClose: () => void
}) {
  const { t } = useTranslation()
  const detail = useQuery({
    queryKey: ['request-trace-detail', props.requestId],
    queryFn: ({ signal }) => getTraceDetail(props.requestId, signal),
    enabled: Boolean(props.requestId),
    retry: false,
    gcTime: 0,
  })
  const data = detail.data
  return (
    <Dialog
      open={Boolean(props.requestId)}
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      title={t('Request trace')}
      description={props.requestId}
      contentClassName='sm:max-w-4xl'
      contentHeight='70dvh'
    >
      {detail.isPending && <LoadingState />}
      {detail.isError && (
        <ErrorState
          onRetry={() => {
            void detail.refetch()
          }}
        />
      )}
      {data && !detail.isError && (
        <div className='space-y-3'>
          <p>
            {t('Upstream attempts')}: {data.request.attempt_count}
          </p>
          <TraceSnapshot
            title={t('Client request')}
            snapshot={data.trace.client_request}
          />
          {data.trace.attempts_truncated && (
            <p role='status'>{t('Trace attempts truncated')}</p>
          )}
          {data.trace.attempts.length === 0 && (
            <p role='status'>{t('No upstream exchange captured')}</p>
          )}
          {data.trace.attempts.map((attempt) => (
            <section
              key={attempt.number}
              className='space-y-2 rounded-md border p-3'
            >
              <h3 className='text-sm font-semibold'>
                {t('Upstream attempt')} #{attempt.number}
              </h3>
              <p className='text-muted-foreground text-xs break-all'>
                {t('Channel')} {attempt.channel_id} · {attempt.method}{' '}
                {attempt.url} · HTTP {attempt.status_code || '—'} ·{' '}
                {attempt.duration_ms} ms
              </p>
              {attempt.error && (
                <p role='status'>{t('Upstream transport failed')}</p>
              )}
              <TraceSnapshot
                title={t('Upstream request')}
                snapshot={attempt.request}
              />
              <TraceSnapshot
                title={t('Upstream response')}
                snapshot={attempt.response}
              />
            </section>
          ))}
          <TraceSnapshot
            title={`${t('Client response')} · HTTP ${data.request.status_code}`}
            snapshot={data.trace.client_response}
          />
        </div>
      )}
    </Dialog>
  )
}
