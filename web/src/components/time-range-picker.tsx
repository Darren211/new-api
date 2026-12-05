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
import { Calendar, ChevronDown } from 'lucide-react'
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import dayjs from '@/lib/dayjs'

export type TimeRange = { start_timestamp: number; end_timestamp: number }
type Preset =
  | 'today'
  | 'yesterday'
  | '24h'
  | '7d'
  | '14d'
  | '30d'
  | 'month'
  | 'last-month'
const PRESETS = [
  { value: 'today', label: 'Today' },
  { value: 'yesterday', label: 'Yesterday' },
  { value: '24h', label: 'Last 24 hours' },
  { value: '7d', label: 'Last 7 days' },
  { value: '14d', label: 'Last 14 days' },
  { value: '30d', label: 'Last 30 days' },
  { value: 'month', label: 'This month' },
  { value: 'last-month', label: 'Last month' },
] as const

export function TimeRangePicker(props: {
  value: TimeRange
  onChange: (range: TimeRange) => void
  disabled?: boolean
}) {
  const { t } = useTranslation()
  const id = useId()
  const [open, setOpen] = useState(false)
  const [preset, setPreset] = useState<Preset | null>('24h')
  const [start, setStart] = useState('')
  const [end, setEnd] = useState('')
  const selected = PRESETS.find((item) => item.value === preset)
  const invalid =
    !start ||
    !end ||
    start > end ||
    end > dayjs().format('YYYY-MM-DD') ||
    dayjs(end).endOf('day').unix() - dayjs(start).startOf('day').unix() >
      62 * 86400

  function selectPreset(value: Preset) {
    const now = dayjs()
    let from = now.subtract(24, 'hour')
    let until = now
    switch (value) {
      case 'today':
        from = now.startOf('day')
        break
      case 'yesterday':
        from = now.subtract(1, 'day').startOf('day')
        until = now.startOf('day')
        break
      case '7d':
        from = now.subtract(7, 'day')
        break
      case '14d':
        from = now.subtract(14, 'day')
        break
      case '30d':
        from = now.subtract(30, 'day')
        break
      case 'month':
        from = now.startOf('month')
        break
      case 'last-month':
        from = now.subtract(1, 'month').startOf('month')
        until = now.startOf('month')
        break
    }
    setPreset(value)
    props.onChange({
      start_timestamp: from.unix(),
      end_timestamp: until.unix(),
    })
    setOpen(false)
  }

  return (
    <div className='flex flex-wrap items-center gap-2'>
      <span className='text-sm font-medium'>{t('Time range')}</span>
      <Popover
        open={open}
        onOpenChange={(next) => {
          if (next) {
            setStart(
              dayjs.unix(props.value.start_timestamp).format('YYYY-MM-DD')
            )
            setEnd(
              dayjs.unix(props.value.end_timestamp - 1).format('YYYY-MM-DD')
            )
          }
          setOpen(next)
        }}
      >
        <PopoverTrigger
          render={
            <Button
              type='button'
              variant='outline'
              disabled={props.disabled}
              aria-label={t('Time range')}
            />
          }
        >
          <Calendar aria-hidden className='size-4' />
          {selected
            ? t(selected.label)
            : `${dayjs.unix(props.value.start_timestamp).format('YYYY/MM/DD')} – ${dayjs.unix(props.value.end_timestamp - 1).format('YYYY/MM/DD')}`}
          <ChevronDown aria-hidden className='size-4' />
        </PopoverTrigger>
        <PopoverContent
          align='start'
          className='w-[min(26rem,calc(100vw-2rem))] gap-0 p-0'
          aria-label={t('Time range')}
        >
          <div className='grid grid-cols-2 gap-1 p-3'>
            {PRESETS.map((item) => (
              <Button
                key={item.value}
                type='button'
                variant={preset === item.value ? 'secondary' : 'ghost'}
                aria-pressed={preset === item.value}
                onClick={() => selectPreset(item.value)}
              >
                {t(item.label)}
              </Button>
            ))}
          </div>
          <div className='space-y-3 border-t p-3'>
            <div className='grid grid-cols-2 gap-3'>
              <div className='min-w-0 space-y-1'>
                <Label htmlFor={`${id}-start`}>{t('Start date')}</Label>
                <Input
                  id={`${id}-start`}
                  type='date'
                  value={start}
                  max={dayjs().format('YYYY-MM-DD')}
                  onChange={(event) => setStart(event.target.value)}
                />
              </div>
              <div className='min-w-0 space-y-1'>
                <Label htmlFor={`${id}-end`}>{t('End date')}</Label>
                <Input
                  id={`${id}-end`}
                  type='date'
                  value={end}
                  min={start}
                  max={dayjs().format('YYYY-MM-DD')}
                  onChange={(event) => setEnd(event.target.value)}
                />
              </div>
            </div>
            <div className='flex justify-end'>
              <Button
                type='button'
                disabled={invalid}
                onClick={() => {
                  props.onChange({
                    start_timestamp: dayjs(start).startOf('day').unix(),
                    end_timestamp: Math.min(
                      dayjs(end).add(1, 'day').startOf('day').unix(),
                      dayjs().unix() + 1
                    ),
                  })
                  setPreset(null)
                  setOpen(false)
                }}
              >
                {t('Apply')}
              </Button>
            </div>
          </div>
        </PopoverContent>
      </Popover>
    </div>
  )
}
