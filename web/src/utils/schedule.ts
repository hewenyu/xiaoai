export const WEEKDAYS = ["sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"] as const;

export type Weekday = (typeof WEEKDAYS)[number];

export interface UtcWindow {
  utc_days?: string[];
  utc_start?: number;
  utc_end?: number;
}

/**
 * 管理员按某个时区填写的窗口。`start`、`end` 是当天的分钟数，`end` 取 1 到 1440；
 * `end` 不大于 `start` 表示窗口延续到次日。
 */
export interface LocalWindow {
  days: Weekday[];
  start: number;
  end: number;
}

const MINUTES_PER_HOUR = 60;
const DAY = 24 * MINUTES_PER_HOUR;
const WEEK = 7 * DAY;
const HHMM_HOUR = 100;
const MS_PER_MINUTE = 60_000;
const MS_PER_SECOND = 1000;

const WEEKDAY_ALIASES: Record<string, number> = Object.fromEntries(
  WEEKDAYS.flatMap((name, index) => [
    [name, index],
    [name.slice(0, 3), index],
  ]),
);

type Span = readonly [start: number, end: number];

const mod = (value: number, base: number) => ((value % base) + base) % base;

export function minutesToHHMM(minutes: number): number {
  return Math.floor(minutes / MINUTES_PER_HOUR) * HHMM_HOUR + (minutes % MINUTES_PER_HOUR);
}

export function hhmmToMinutes(hhmm: number): number {
  return Math.floor(hhmm / HHMM_HOUR) * MINUTES_PER_HOUR + (hhmm % HHMM_HOUR);
}

/** `"06:30"` 得到 390，`"24:00"` 得到 1440；格式不对得到 `null`。 */
export function parseClock(text: string): number | null {
  const match = /^(\d{1,2}):(\d{2})$/.exec(text.trim());
  if (!match) return null;
  const hours = Number(match[1]);
  const minutes = Number(match[2]);
  if (minutes >= MINUTES_PER_HOUR) return null;
  const total = hours * MINUTES_PER_HOUR + minutes;
  return total <= DAY ? total : null;
}

export function formatClock(minutes: number): string {
  const hours = Math.floor(minutes / MINUTES_PER_HOUR);
  return `${String(hours).padStart(2, "0")}:${String(minutes % MINUTES_PER_HOUR).padStart(2, "0")}`;
}

/** `"+08:00"`、`"-0330"`、`"UTC+8"` 得到相对 UTC 的分钟数；格式不对得到 `null`。 */
export function parseOffset(text: string): number | null {
  const match = /^(?:UTC|GMT)?\s*([+-])(\d{1,2})(?::?(\d{2}))?$/i.exec(text.trim());
  if (!match) return null;
  const hours = Number(match[2]);
  const minutes = Number(match[3] ?? "0");
  if (hours > 14 || minutes >= MINUTES_PER_HOUR) return null;
  const total = hours * MINUTES_PER_HOUR + minutes;
  return match[1] === "-" ? -total : total;
}

export function formatOffset(offsetMinutes: number): string {
  const sign = offsetMinutes < 0 ? "-" : "+";
  return `UTC${sign}${formatClock(Math.abs(offsetMinutes))}`;
}

function localWindowLength(window: LocalWindow): number {
  return window.end > window.start ? window.end - window.start : window.end + DAY - window.start;
}

/** 窗口不能换算时返回原因，否则返回 `null`。 */
export function localWindowError(window: LocalWindow): string | null {
  if (window.days.length === 0) return "至少勾选一天";
  const minutesValid = (value: number) => Number.isInteger(value) && value >= 0 && value <= DAY;
  if (!minutesValid(window.start) || !minutesValid(window.end)) return "时间写成 HH:MM，范围 00:00 到 24:00";
  if (window.start === DAY) return "开始时间不能是 24:00";
  if (window.end === 0) return "结束时间写 24:00，不写 00:00";
  if (window.start === window.end) return "开始和结束时间不能相同";
  return null;
}

function shiftSpan(span: Span, delta: number): Span {
  const start = mod(span[0] + delta, WEEK);
  return [start, start + (span[1] - span[0])];
}

/** 合并相交或相邻的时段，包括绕过周六 24:00 回到周日 00:00 的。结果按起点排序。 */
function mergeSpans(spans: Span[]): Span[] {
  const linear: [number, number][] = [];
  for (const [start, end] of spans) {
    if (end <= WEEK) {
      linear.push([start, end]);
    } else {
      linear.push([start, WEEK], [0, Math.min(end - WEEK, WEEK)]);
    }
  }
  linear.sort((a, b) => a[0] - b[0]);
  const merged: [number, number][] = [];
  for (const [start, end] of linear) {
    const last = merged[merged.length - 1];
    if (last && start <= last[1]) {
      last[1] = Math.max(last[1], end);
    } else {
      merged.push([start, end]);
    }
  }
  const first = merged[0];
  const last = merged[merged.length - 1];
  if (merged.length > 1 && first[0] === 0 && last[1] === WEEK) {
    merged.shift();
    merged[merged.length - 1] = [last[0], WEEK + first[1]];
  }
  return merged;
}

interface DayPiece {
  day: number;
  start: number;
  end: number;
}

function splitAtMidnights(span: Span): DayPiece[] {
  const pieces: DayPiece[] = [];
  let cursor = span[0];
  while (cursor < span[1]) {
    const dayStart = Math.floor(cursor / DAY) * DAY;
    const pieceEnd = Math.min(span[1], dayStart + DAY);
    pieces.push({ day: mod(dayStart / DAY, 7), start: cursor - dayStart, end: pieceEnd - dayStart });
    cursor = pieceEnd;
  }
  return pieces;
}

function groupByClock(pieces: DayPiece[]): DayPiece[][] {
  const groups = new Map<string, DayPiece[]>();
  for (const piece of pieces) {
    const key = `${piece.start}-${piece.end}`;
    const group = groups.get(key);
    if (group) {
      group.push(piece);
    } else {
      groups.set(key, [piece]);
    }
  }
  return [...groups.values()];
}

const sortedWeekdays = (days: number[]): Weekday[] => [...new Set(days)].sort((a, b) => a - b).map((day) => WEEKDAYS[day]);

/**
 * 把按 `offsetMinutes`（本地时间减 UTC 的分钟数）填写的窗口换算成不跨 UTC 零点的子窗口。
 * 换算后跨 UTC 零点的时段拆成 `[起点, 24:00)` 和 `[00:00, 终点)` 两段，第二段落在后一天。
 */
export function localToUtcWindows(windows: LocalWindow[], offsetMinutes: number): UtcWindow[] {
  const spans: Span[] = [];
  for (const window of windows) {
    const error = localWindowError(window);
    if (error) throw new RangeError(error);
    const length = localWindowLength(window);
    for (const day of window.days) {
      const start = WEEKDAYS.indexOf(day) * DAY + window.start;
      spans.push(shiftSpan([start, start + length], -offsetMinutes));
    }
  }
  if (spans.length === 0) return [];
  const pieces = mergeSpans(spans).flatMap(splitAtMidnights);
  return groupByClock(pieces).map((group) => ({
    utc_days: sortedWeekdays(group.map((piece) => piece.day)),
    utc_start: minutesToHHMM(group[0].start),
    utc_end: minutesToHHMM(group[0].end),
  }));
}

function utcWindowSpans(window: UtcWindow): Span[] {
  const start = hhmmToMinutes(window.utc_start ?? 0);
  const end = window.utc_end ? hhmmToMinutes(window.utc_end) : DAY;
  if (start >= end) return [];
  const named = (window.utc_days ?? []).map((name) => WEEKDAY_ALIASES[name.trim().toLowerCase()]);
  const days = named.length === 0 ? WEEKDAYS.map((_, index) => index) : named.filter((day) => day !== undefined);
  return days.map((day) => [day * DAY + start, day * DAY + end] as const);
}

/**
 * `localToUtcWindows` 的逆运算：把 UTC 子窗口换算回 `offsetMinutes` 时区的窗口。
 * 在 UTC 零点两侧首尾相接的两段合并成一个本地窗口。
 */
export function utcToLocalWindows(windows: UtcWindow[], offsetMinutes: number): LocalWindow[] {
  const spans = windows.flatMap(utcWindowSpans).map((span) => shiftSpan(span, offsetMinutes));
  if (spans.length === 0) return [];
  const pieces: DayPiece[] = [];
  for (const span of mergeSpans(spans)) {
    const length = span[1] - span[0];
    const startOfDay = span[0] % DAY;
    if (length < DAY || (length === DAY && startOfDay === 0)) {
      const end = startOfDay + length;
      pieces.push({ day: Math.floor(span[0] / DAY), start: startOfDay, end: end > DAY ? end - DAY : end });
    } else {
      pieces.push(...splitAtMidnights(span));
    }
  }
  return groupByClock(pieces).map((group) => ({
    days: sortedWeekdays(group.map((piece) => piece.day)),
    start: group[0].start,
    end: group[0].end,
  }));
}

/** `"2026-12-08 06:00"` 按 `offsetMinutes` 时区解释，得到 Unix 秒；格式或日期不对得到 `null`。 */
export function zonedToUnix(text: string, offsetMinutes: number): number | null {
  const match = /^(\d{4})-(\d{2})-(\d{2})[ T](\d{2}):(\d{2})$/.exec(text.trim());
  if (!match) return null;
  const [year, month, day, hours, minutes] = match.slice(1).map(Number);
  if (hours > 23 || minutes >= MINUTES_PER_HOUR) return null;
  const asUtc = Date.UTC(year, month - 1, day, hours, minutes);
  const check = new Date(asUtc);
  if (check.getUTCFullYear() !== year || check.getUTCMonth() !== month - 1 || check.getUTCDate() !== day) return null;
  return (asUtc - offsetMinutes * MS_PER_MINUTE) / MS_PER_SECOND;
}

export function unixToZoned(unixSeconds: number, offsetMinutes: number): string {
  const shifted = new Date(unixSeconds * MS_PER_SECOND + offsetMinutes * MS_PER_MINUTE);
  const pad = (value: number) => String(value).padStart(2, "0");
  const date = `${shifted.getUTCFullYear()}-${pad(shifted.getUTCMonth() + 1)}-${pad(shifted.getUTCDate())}`;
  return `${date} ${pad(shifted.getUTCHours())}:${pad(shifted.getUTCMinutes())}`;
}
