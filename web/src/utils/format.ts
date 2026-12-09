import { formatClock, hhmmToMinutes, type UtcWindow, WEEKDAYS, type Weekday } from "./schedule";

const SECONDS_PER_MINUTE = 60;
const SECONDS_PER_HOUR = 3600;
const RATIO_TO_ZHE = 10;
const MINUTES_PER_DAY = 1440;
const PLACEHOLDER = "—";

export const WEEKDAY_LABELS: Record<Weekday, string> = {
  sunday: "周日",
  monday: "周一",
  tuesday: "周二",
  wednesday: "周三",
  thursday: "周四",
  friday: "周五",
  saturday: "周六",
};

/** 最多 `maxDecimals` 位小数，去掉末尾的 0 后至少留 `minDecimals` 位。 */
export function trimDecimals(value: number, maxDecimals: number, minDecimals = 0): string {
  const [whole, fraction = ""] = value.toFixed(maxDecimals).split(".");
  const trimmed = fraction.replace(/0+$/, "").padEnd(minDecimals, "0");
  return trimmed ? `${whole}.${trimmed}` : whole;
}

/** `0.28` 写成 `2.8 折`。 */
export function formatZhe(ratio: number): string {
  return `${trimDecimals(ratio * RATIO_TO_ZHE, 2)} 折`;
}

/** `0.28` 写成 `0.28x`。 */
export function formatRatio(ratio: number): string {
  return `${trimDecimals(ratio, 4, 2)}x`;
}

export function formatUsd(value: number): string {
  return `$${trimDecimals(value, 4, 2)}`;
}

/** `75` 写成 `1m 15s`，`3725` 写成 `1h 02m`；负数按 0 处理。 */
export function formatDuration(totalSeconds: number): string {
  const seconds = Math.max(0, Math.ceil(totalSeconds));
  const pad = (value: number) => String(value).padStart(2, "0");
  if (seconds >= SECONDS_PER_HOUR) {
    return `${Math.floor(seconds / SECONDS_PER_HOUR)}h ${pad(Math.floor((seconds % SECONDS_PER_HOUR) / SECONDS_PER_MINUTE))}m`;
  }
  if (seconds >= SECONDS_PER_MINUTE) {
    return `${Math.floor(seconds / SECONDS_PER_MINUTE)}m ${pad(seconds % SECONDS_PER_MINUTE)}s`;
  }
  return `${seconds}s`;
}

/** RFC 3339 时刻写成本机时区的 `HH:MM:SS`；`null` 或无法解析时是 `—`。 */
export function formatLocalTime(iso: string | null): string {
  if (!iso) return PLACEHOLDER;
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return PLACEHOLDER;
  const pad = (value: number) => String(value).padStart(2, "0");
  return `${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`;
}

export function formatMs(value: number | null): string {
  return value === null ? PLACEHOLDER : `${Math.round(value)} ms`;
}

export function formatTps(value: number | null): string {
  return value === null ? PLACEHOLDER : `${trimDecimals(value, 1)} TPS`;
}

export function describeUtcWindow(window: UtcWindow): string {
  const named = window.utc_days ?? [];
  const labels: Record<string, string> = WEEKDAY_LABELS;
  const days =
    named.length === 0 || named.length === WEEKDAYS.length
      ? "每天"
      : named.map((day) => labels[day.trim().toLowerCase()] ?? day).join("、");
  const start = formatClock(hhmmToMinutes(window.utc_start ?? 0));
  const end = formatClock(window.utc_end ? hhmmToMinutes(window.utc_end) : MINUTES_PER_DAY);
  return `${days} ${start}–${end}`;
}
