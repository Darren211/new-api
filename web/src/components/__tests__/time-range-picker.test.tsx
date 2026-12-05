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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { TimeRangePicker } from '@/components/time-range-picker'
import dayjs from '@/lib/dayjs'

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date(2026, 11, 5, 12, 0, 0))
})
afterEach(() => {
  vi.useRealTimers()
})

it('offers all eight presets and applies the exact rolling 14-day range', async () => {
  const user = userEvent.setup()
  const onChange = vi.fn()
  render(
    <TimeRangePicker
      value={{
        start_timestamp: dayjs().subtract(1, 'day').unix(),
        end_timestamp: dayjs().unix(),
      }}
      onChange={onChange}
    />
  )
  await user.click(screen.getByRole('button', { name: 'Time range' }))
  for (const name of [
    'Today',
    'Yesterday',
    'Last 24 hours',
    'Last 7 days',
    'Last 14 days',
    'Last 30 days',
    'This month',
    'Last month',
  ]) {
    expect(screen.getByRole('button', { name })).toBeVisible()
  }
  await user.click(screen.getByRole('button', { name: 'Last 14 days' }))
  expect(onChange).toHaveBeenCalledWith({
    start_timestamp: dayjs().subtract(14, 'day').unix(),
    end_timestamp: dayjs().unix(),
  })
  await waitFor(() =>
    expect(screen.queryByLabelText('Start date')).not.toBeInTheDocument()
  )
})

it('applies custom dates inclusively and disables reversed ranges', async () => {
  const user = userEvent.setup()
  const onChange = vi.fn()
  render(
    <TimeRangePicker
      value={{
        start_timestamp: dayjs().subtract(1, 'day').unix(),
        end_timestamp: dayjs().unix(),
      }}
      onChange={onChange}
    />
  )
  await user.click(screen.getByRole('button', { name: 'Time range' }))
  const start = screen.getByLabelText('Start date')
  const end = screen.getByLabelText('End date')
  await user.clear(start)
  expect(screen.getByRole('button', { name: 'Apply' })).toBeDisabled()
  await user.type(start, '2026-12-03')
  await user.clear(end)
  await user.type(end, '2026-12-02')
  expect(screen.getByRole('button', { name: 'Apply' })).toBeDisabled()
  await user.clear(end)
  await user.type(end, '2026-12-04')
  await user.click(screen.getByRole('button', { name: 'Apply' }))
  expect(onChange).toHaveBeenCalledWith({
    start_timestamp: dayjs('2026-12-03').unix(),
    end_timestamp: dayjs('2026-12-05').unix(),
  })
})

it('keeps the previous selection when the popup is dismissed with Escape', async () => {
  const user = userEvent.setup()
  const onChange = vi.fn()
  render(
    <TimeRangePicker
      value={{
        start_timestamp: dayjs().subtract(1, 'day').unix(),
        end_timestamp: dayjs().unix(),
      }}
      onChange={onChange}
    />
  )
  await user.click(screen.getByRole('button', { name: 'Time range' }))
  await user.keyboard('{Escape}')
  expect(onChange).not.toHaveBeenCalled()
  await waitFor(() =>
    expect(screen.queryByLabelText('Start date')).not.toBeInTheDocument()
  )
})
