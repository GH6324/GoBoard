import { DateTime } from "@goboard/shared/lib/date-time"
import {
  useState,
  type KeyboardEvent,
  type PointerEvent,
  type ReactNode,
} from "react"

// 给按天的简图加上读数：指针移到图上、点按或用方向键时，显示最近一天的数值。children 绘制图形
export function DayChart({
  label,
  name,
  days,
  values,
  peak = Math.max(...values, 1),
  bars = false,
  format,
  className,
  children,
}: {
  // 图表的无障碍名称
  label: string
  // 数值的名称，如“收入”
  name: string
  // 2026-01-31 形式的日期，与 values 一一对应
  days: string[]
  values: number[]
  peak?: number
  // 柱状图每天占一格，折线图首尾两天在左右边缘
  bars?: boolean
  format: (value: number) => string
  className: string
  children: (selected?: number) => ReactNode
}) {
  const [chosen, setChosen] = useState<number>()
  const last = days.length - 1
  const selected = chosen === undefined ? undefined : Math.min(chosen, last)
  const current = selected ?? last
  const value = values[current]!
  const day = DateTime.formatDay(days[current]!)
  const x = bars
    ? ((current + 0.5) / days.length) * 100
    : last
      ? (current / last) * 100
      : 50

  function handlePointer(event: PointerEvent<HTMLDivElement>) {
    const { left, width } = event.currentTarget.getBoundingClientRect()
    const part = (event.clientX - left) / width
    const index = bars
      ? Math.floor(part * days.length)
      : Math.round(part * last)
    setChosen(Math.min(last, Math.max(0, index)))
  }

  function handleKey(event: KeyboardEvent) {
    if (event.key === "Escape") return setChosen(undefined)
    const target = {
      ArrowLeft: current - 1,
      ArrowDown: current - 1,
      ArrowRight: current + 1,
      ArrowUp: current + 1,
      Home: 0,
      End: last,
    }[event.key]
    if (target === undefined) return
    event.preventDefault()
    setChosen(Math.min(last, Math.max(0, target)))
  }

  return (
    <div
      role="slider"
      tabIndex={0}
      aria-label={label}
      aria-valuemin={1}
      aria-valuemax={days.length}
      aria-valuenow={current + 1}
      aria-valuetext={`${day}, ${name} ${format(value)}`}
      dir="ltr"
      className={`relative touch-pan-y rounded-sm outline-none focus-visible:ring-3 focus-visible:ring-ring/60 ${className}`}
      onPointerMove={handlePointer}
      onPointerDown={handlePointer}
      // 手指抬起也会触发，点按后保留读数，直到点按别处
      onPointerLeave={(event) => {
        if (event.pointerType === "mouse") setChosen(undefined)
      }}
      onFocus={() => setChosen((index) => index ?? last)}
      onBlur={() => setChosen(undefined)}
      onKeyDown={handleKey}
    >
      {children(selected)}
      {selected !== undefined && (
        <div aria-hidden className="pointer-events-none">
          {!bars && (
            <>
              <div
                className="absolute inset-y-0 border-s border-foreground/40"
                style={{ left: `${x}%` }}
              />
              <div
                className="absolute size-2.5 -translate-x-1/2 translate-y-1/2 rounded-full bg-primary ring-2 ring-card"
                style={{ left: `${x}%`, bottom: `${(value / peak) * 100}%` }}
              />
            </>
          )}
          {/* 平移与位置相同的比例，靠近两端时也不超出图表 */}
          <dl
            className="absolute bottom-full z-10 mb-2 grid w-max grid-cols-1 gap-1 rounded-lg bg-foreground px-4 py-3 text-sm whitespace-nowrap text-background shadow-lg tabular-nums"
            style={{ left: `${x}%`, transform: `translateX(-${x}%)` }}
          >
            <dt className="text-background/70">{day}</dt>
            <dd className="flex gap-4 font-medium">
              <span>{name}</span>
              <span className="ms-auto">{format(value)}</span>
            </dd>
          </dl>
        </div>
      )}
    </div>
  )
}
