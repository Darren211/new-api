import { useTranslation } from 'react-i18next'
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
import { Pie, PieChart } from 'recharts'

import { EmptyState } from '@/components/empty-state'
import {
  ChartContainer,
  ChartTooltip,
  ChartTooltipContent,
} from '@/components/ui/chart'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import type { TraceStats } from './api'

export function StatusDistribution(props: {
  statuses: TraceStats['statuses']
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const total = props.statuses.reduce((sum, status) => sum + status.count, 0)
  if (!total) return <EmptyState />
  const data = props.statuses.map((status, index) => ({
    ...status,
    name: `HTTP ${status.status_code}`,
    fill: `var(--chart-${(index % 5) + 1})`,
  }))
  return (
    <div className='space-y-3'>
      <ChartContainer
        config={{ count: { label: t('Total requests') } }}
        className='mx-auto h-64 w-full max-w-sm'
      >
        <PieChart>
          <Pie
            data={data}
            dataKey='count'
            nameKey='name'
            innerRadius='60%'
            outerRadius='85%'
            isAnimationActive={false}
          />
          <ChartTooltip content={<ChartTooltipContent />} />
        </PieChart>
      </ChartContainer>
      <ul aria-label={t('HTTP status distribution')} className='space-y-2'>
        {data.map((status) => (
          <li key={status.status_code} className='flex justify-between gap-4'>
            <span>{status.name}</span>
            <span>
              {formatNumber(status.count, locale)} ·{' '}
              {formatNumber((status.count / total) * 100, locale)}%
            </span>
          </li>
        ))}
      </ul>
    </div>
  )
}
