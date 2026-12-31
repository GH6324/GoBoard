import { Popover } from "@base-ui/react/popover"
import { cn } from "cn"
import { Fragment } from "react"
import { Link } from "react-router"

export interface RankDetail {
  label: string
  value: string
  // 涨跌，大于 0 显示为绿色，小于 0 显示为红色
  trend?: number
}

// 横向排行，按 items 的顺序显示，条形长度相对最大值
export function RankList({
  label,
  items,
  format,
}: {
  label: string
  items: {
    id: number | string
    name: string
    value: number
    // 悬停或点按条形时显示的各项名称与数值，如上期流量与变化率
    details?: RankDetail[]
    // 详情页，没有时不能点击
    to?: string
  }[]
  format: (value: number) => string
}) {
  const max = Math.max(...items.map(({ value }) => value))

  return (
    <ol aria-label={label} className="grid gap-3 text-sm compact:gap-2">
      {items.map(({ id, name, value, details, to }) => (
        <li key={id} className="relative isolate grid grid-cols-1 gap-1">
          <div className="flex items-baseline justify-between gap-3">
            {to ? (
              <Link
                to={to}
                title={name}
                className="z-1 -my-3 min-w-11 rounded-sm py-3 outline-none hover:underline focus-visible:ring-3 focus-visible:ring-ring/60 compact:-my-1 compact:py-1"
              >
                <bdi className="block truncate">{name}</bdi>
              </Link>
            ) : (
              <bdi className="z-1 min-w-0 truncate" title={name}>
                {name}
              </bdi>
            )}
            <span className="shrink-0 font-medium tabular-nums">
              {format(value)}
            </span>
          </div>
          <div aria-hidden className="h-2">
            <div
              className="h-full min-w-1 rounded-e-sm bg-chart-1"
              style={{ width: `${max > 0 ? (value / max) * 100 : 0}%` }}
            />
          </div>
          {details && (
            <Popover.Root>
              {/* 覆盖整行，触控区域足够大；名称的链接在它上面，条形处除外 */}
              <Popover.Trigger
                openOnHover
                delay={100}
                className="absolute inset-x-0 -inset-y-1.5 cursor-default rounded-sm outline-none focus-visible:ring-3 focus-visible:ring-ring/60 compact:-inset-y-1"
              >
                <span className="absolute inset-x-0 bottom-0 z-2 h-4" />
                <span className="sr-only">
                  {details
                    .map(({ label, value }) => `${label} ${value}`)
                    .join(", ")}
                </span>
              </Popover.Trigger>
              <Popover.Portal>
                {/* 两侧都放不下时显示在下方 */}
                <Popover.Positioner
                  side="inline-end"
                  align="start"
                  sideOffset={8}
                  collisionPadding={8}
                  className="pointer-events-none z-50"
                >
                  <Popover.Popup
                    aria-label={name}
                    className="max-w-(--available-width) rounded-lg bg-foreground px-4 py-3 text-sm text-background shadow-lg outline-none"
                  >
                    <dl className="grid grid-cols-[auto_auto] gap-x-6 gap-y-2">
                      {details.map(({ label, value, trend = 0 }) => (
                        <Fragment key={label}>
                          <dt className="text-background/70">{label}</dt>
                          <dd
                            // 弹出框的底色与页面相反，深浅两套颜色也相反
                            className={cn(
                              "font-medium tabular-nums",
                              trend > 0 &&
                                "text-emerald-400 dark:text-emerald-700",
                              trend < 0 && "text-red-400 dark:text-red-700"
                            )}
                          >
                            {value}
                          </dd>
                        </Fragment>
                      ))}
                    </dl>
                  </Popover.Popup>
                </Popover.Positioner>
              </Popover.Portal>
            </Popover.Root>
          )}
        </li>
      ))}
    </ol>
  )
}
