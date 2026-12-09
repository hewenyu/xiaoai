import type { Filters, Group, GroupPayload, PriceMode, Protocol, Schedule } from "../api/types";
import {
  formatClock,
  type LocalWindow,
  localToUtcWindows,
  localWindowError,
  parseClock,
  unixToZoned,
  type UtcWindow,
  utcToLocalWindows,
  type Weekday,
  zonedToUnix,
} from "../utils/schedule";

export const QUANTIZATIONS = ["fp32", "bf16", "fp16", "fp8", "mxfp8", "int8", "fp6", "nvfp4", "mxfp4", "fp4", "int4", "unknown"];

const DEFAULT_RATIO = "0.5";
const DEFAULT_FAILOVER_TTFT_MS = "2500";
const DEFAULT_COOLDOWN_SEC = "90";
const DEFAULT_GRACE_BUFFER_SEC = "15";

const LIMITS = {
  aliasBytes: 128,
  ratio: { min: 0.01, max: 1 },
  failoverTtftMs: { min: 1, max: 600_000 },
  cooldownSec: { min: 0, max: 86_400 },
  graceBufferSec: { min: 0, max: 3600 },
  uptime: { min: 0, max: 100 },
};

const MODEL_ID = /^[^/\s]+\/[^/\s]+$/;

export interface ModelRow {
  key: number;
  modelId: string;
  tier: string;
}

export interface WindowRow {
  key: number;
  days: Weekday[];
  start: string;
  end: string;
}

/** 编辑中的路由组。数字字段保持输入框里的文本，保存时才解析。 */
export interface GroupForm {
  alias: string;
  protocol: Protocol;
  enabled: boolean;
  priceMode: PriceMode;
  baselinePrompt: string;
  baselineCompletion: string;
  ratio: string;
  failoverTtftMs: string;
  cooldownSec: string;
  models: ModelRow[];
  allowedQuantizations: string[];
  toolsQuantizations: string[];
  minContextLength: string;
  minUptime: string;
  maxTtftP90Ms: string;
  minThroughputP90Tps: string;
  blockedProviders: string[];
  graceBufferSec: string;
  /** 时间窗和起止时刻按这个时区填写：本地时间减 UTC 的分钟数。 */
  zoneOffset: number;
  validFrom: string;
  validUntil: string;
  windows: WindowRow[];
  /** 原记录的 `filters` 和 `schedule`：表单没有对应输入的字段保存时原样带回。 */
  baseFilters: Filters;
  baseSchedule: Schedule;
}

export type FormErrors = Record<string, string>;

let nextRowKey = 1;
const rowKey = () => nextRowKey++;

export const newModelRow = (): ModelRow => ({ key: rowKey(), modelId: "", tier: "1" });

export const newWindowRow = (): WindowRow => ({ key: rowKey(), days: [], start: "09:00", end: "18:00" });

const numberText = (value: number | undefined) => (value ? String(value) : "");

export function emptyForm(zoneOffset: number): GroupForm {
  return {
    alias: "",
    protocol: "both",
    enabled: true,
    priceMode: "blended",
    baselinePrompt: "",
    baselineCompletion: "",
    ratio: DEFAULT_RATIO,
    failoverTtftMs: DEFAULT_FAILOVER_TTFT_MS,
    cooldownSec: DEFAULT_COOLDOWN_SEC,
    models: [newModelRow()],
    allowedQuantizations: [],
    toolsQuantizations: [],
    minContextLength: "",
    minUptime: "",
    maxTtftP90Ms: "",
    minThroughputP90Tps: "",
    blockedProviders: [],
    graceBufferSec: DEFAULT_GRACE_BUFFER_SEC,
    zoneOffset,
    validFrom: "",
    validUntil: "",
    windows: [],
    baseFilters: {},
    baseSchedule: {},
  };
}

const windowRows = (windows: UtcWindow[], zoneOffset: number): WindowRow[] =>
  utcToLocalWindows(windows, zoneOffset).map((window) => ({
    key: rowKey(),
    days: window.days,
    start: formatClock(window.start),
    end: formatClock(window.end),
  }));

export function formOf(group: Group, zoneOffset: number): GroupForm {
  const { filters, schedule } = group;
  return {
    alias: group.alias,
    protocol: group.protocol,
    enabled: group.enabled,
    priceMode: group.price_mode,
    baselinePrompt: String(group.baseline_prompt_1m),
    baselineCompletion: String(group.baseline_completion_1m),
    ratio: String(group.max_discount_ratio),
    failoverTtftMs: String(group.failover_ttft_ms),
    cooldownSec: String(group.cooldown_sec),
    models: group.models.map((model) => ({ key: rowKey(), modelId: model.model_id, tier: String(model.tier) })),
    allowedQuantizations: filters.allowed_quantizations ?? [],
    toolsQuantizations: filters.tools_quantizations ?? [],
    minContextLength: numberText(filters.min_context_length),
    minUptime: numberText(filters.min_uptime),
    maxTtftP90Ms: numberText(filters.max_ttft_p90_ms),
    minThroughputP90Tps: numberText(filters.min_throughput_p90_tps),
    blockedProviders: group.blocked_providers,
    graceBufferSec: String(schedule.grace_buffer_sec ?? DEFAULT_GRACE_BUFFER_SEC),
    zoneOffset,
    validFrom: schedule.valid_from === undefined ? "" : unixToZoned(schedule.valid_from, zoneOffset),
    validUntil: schedule.valid_until === undefined ? "" : unixToZoned(schedule.valid_until, zoneOffset),
    windows: windowRows(schedule.windows ?? [], zoneOffset),
    baseFilters: filters,
    baseSchedule: schedule,
  };
}

function parseWindow(row: WindowRow): LocalWindow | string {
  const start = parseClock(row.start);
  const end = parseClock(row.end);
  if (start === null || end === null) return "时间写成 HH:MM，范围 00:00 到 24:00";
  const window = { days: row.days, start, end };
  return localWindowError(window) ?? window;
}

/** 表单里的时间窗换算成 UTC 子窗口；有一行填得不对时得到 `null`。 */
export function utcWindowsOf(form: GroupForm): UtcWindow[] | null {
  const windows: LocalWindow[] = [];
  for (const row of form.windows) {
    const parsed = parseWindow(row);
    if (typeof parsed === "string") return null;
    windows.push(parsed);
  }
  return localToUtcWindows(windows, form.zoneOffset);
}

/** 换一个时区查看同一份规则：时间窗和起止时刻对应的 UTC 时刻不变。填得不对的行原样保留。 */
export function rezone(form: GroupForm, zoneOffset: number): GroupForm {
  const utc = utcWindowsOf(form);
  const moment = (text: string) => {
    const unix = zonedToUnix(text, form.zoneOffset);
    return unix === null ? text : unixToZoned(unix, zoneOffset);
  };
  return {
    ...form,
    zoneOffset,
    windows: utc === null ? form.windows : windowRows(utc, zoneOffset),
    validFrom: moment(form.validFrom),
    validUntil: moment(form.validUntil),
  };
}

const blank = (text: string) => text.trim() === "";

function parseNumber(text: string, integer: boolean): number | null {
  if (blank(text)) return null;
  const value = Number(text);
  if (!Number.isFinite(value)) return null;
  return integer && !Number.isInteger(value) ? null : value;
}

const within = (value: number | null, range: { min: number; max: number }) =>
  value !== null && value >= range.min && value <= range.max;

const optionalAtLeastZero = (text: string, integer: boolean) => {
  if (blank(text)) return true;
  const value = parseNumber(text, integer);
  return value !== null && value >= 0;
};

/** 每个填得不对的字段对应一条说明；键是字段名，候选模型和时间窗的键是 `model-<key>`、`window-<key>`。 */
export function validateForm(form: GroupForm): FormErrors {
  const errors: FormErrors = {};
  const alias = form.alias.trim();
  if (alias === "") errors.alias = "填一个别名，下游请求用它作 model。";
  else if (new TextEncoder().encode(alias).length > LIMITS.aliasBytes) errors.alias = `别名不超过 ${LIMITS.aliasBytes} 字节。`;

  const positive = (text: string) => (parseNumber(text, false) ?? 0) > 0;
  if (!positive(form.baselinePrompt)) errors.baselinePrompt = "填一个大于 0 的价格。";
  if (!positive(form.baselineCompletion)) errors.baselineCompletion = "填一个大于 0 的价格。";
  if (!within(parseNumber(form.ratio, false), LIMITS.ratio)) {
    errors.ratio = `填 ${LIMITS.ratio.min} 到 ${LIMITS.ratio.max} 之间的数，0.5 是五折。`;
  }
  if (!within(parseNumber(form.failoverTtftMs, true), LIMITS.failoverTtftMs)) {
    errors.failoverTtftMs = `填 ${LIMITS.failoverTtftMs.min} 到 ${LIMITS.failoverTtftMs.max} 之间的整数。`;
  }
  if (!within(parseNumber(form.cooldownSec, true), LIMITS.cooldownSec)) {
    errors.cooldownSec = `填 ${LIMITS.cooldownSec.min} 到 ${LIMITS.cooldownSec.max} 之间的整数。`;
  }

  if (form.models.length === 0) errors.models = "至少要有一个候选模型。";
  const seen = new Set<string>();
  for (const row of form.models) {
    const id = row.modelId.trim();
    const tier = parseNumber(row.tier, true);
    if (!MODEL_ID.test(id)) errors[`model-${row.key}`] = "模型 ID 写成 author/slug，如 deepseek/deepseek-chat。";
    else if (seen.has(id)) errors[`model-${row.key}`] = "这个模型已经在列表里。";
    else if (tier === null || tier < 1) errors[`model-${row.key}`] = "梯队填不小于 1 的整数。";
    seen.add(id);
  }

  if (!optionalAtLeastZero(form.minContextLength, true)) errors.minContextLength = "填不为负的整数，留空不限。";
  if (!blank(form.minUptime) && !within(parseNumber(form.minUptime, false), LIMITS.uptime)) {
    errors.minUptime = "填 0 到 100 之间的百分比，留空不限。";
  }
  if (!optionalAtLeastZero(form.maxTtftP90Ms, false)) errors.maxTtftP90Ms = "填不为负的毫秒数，留空不限。";
  if (!optionalAtLeastZero(form.minThroughputP90Tps, false)) errors.minThroughputP90Tps = "填不为负的数，留空不限。";

  if (!within(parseNumber(form.graceBufferSec, true), LIMITS.graceBufferSec)) {
    errors.graceBufferSec = `填 ${LIMITS.graceBufferSec.min} 到 ${LIMITS.graceBufferSec.max} 之间的整数。`;
  }
  const from = blank(form.validFrom) ? undefined : zonedToUnix(form.validFrom, form.zoneOffset);
  const until = blank(form.validUntil) ? undefined : zonedToUnix(form.validUntil, form.zoneOffset);
  if (from === null) errors.validFrom = "写成 2026-12-08 06:00 的形式，留空不限。";
  if (until === null) errors.validUntil = "写成 2026-12-08 06:00 的形式，留空不限。";
  if (typeof from === "number" && typeof until === "number" && from >= until) {
    errors.validUntil = "失效时刻要晚于生效时刻。";
  }
  for (const row of form.windows) {
    const parsed = parseWindow(row);
    if (typeof parsed === "string") errors[`window-${row.key}`] = `${parsed}。`;
  }
  return errors;
}

function assign<T extends object, K extends keyof T>(target: T, key: K, value: T[K] | undefined) {
  if (value === undefined) delete target[key];
  else target[key] = value;
}

const optionalNumber = (text: string) => {
  const value = parseNumber(text, false);
  return value ? value : undefined;
};

const nonEmpty = <T>(items: T[]) => (items.length > 0 ? items : undefined);

/** 按 `QUANTIZATIONS` 的顺序排列；表单不认识的值排在后面，不丢。 */
const orderedQuantizations = (selected: string[]) => [
  ...QUANTIZATIONS.filter((quantization) => selected.includes(quantization)),
  ...selected.filter((quantization) => !QUANTIZATIONS.includes(quantization)),
];

/** 通过了 `validateForm` 的表单对应的完整请求体。 */
export function payloadOfForm(form: GroupForm): GroupPayload {
  const filters: Filters = { ...form.baseFilters };
  assign(filters, "min_context_length", optionalNumber(form.minContextLength));
  assign(filters, "allowed_quantizations", nonEmpty(orderedQuantizations(form.allowedQuantizations)));
  assign(filters, "tools_quantizations", nonEmpty(orderedQuantizations(form.toolsQuantizations)));
  assign(filters, "min_uptime", optionalNumber(form.minUptime));
  assign(filters, "max_ttft_p90_ms", optionalNumber(form.maxTtftP90Ms));
  assign(filters, "min_throughput_p90_tps", optionalNumber(form.minThroughputP90Tps));

  const schedule: Schedule = { ...form.baseSchedule };
  assign(schedule, "grace_buffer_sec", Number(form.graceBufferSec));
  assign(schedule, "valid_from", blank(form.validFrom) ? undefined : (zonedToUnix(form.validFrom, form.zoneOffset) ?? undefined));
  assign(schedule, "valid_until", blank(form.validUntil) ? undefined : (zonedToUnix(form.validUntil, form.zoneOffset) ?? undefined));
  assign(schedule, "windows", nonEmpty(utcWindowsOf(form) ?? []));

  return {
    alias: form.alias.trim(),
    protocol: form.protocol,
    enabled: form.enabled,
    baseline_prompt_1m: Number(form.baselinePrompt),
    baseline_completion_1m: Number(form.baselineCompletion),
    max_discount_ratio: Number(form.ratio),
    price_mode: form.priceMode,
    failover_ttft_ms: Number(form.failoverTtftMs),
    cooldown_sec: Number(form.cooldownSec),
    models: form.models.map((row) => ({ model_id: row.modelId.trim(), tier: Number(row.tier) })),
    filters,
    schedule,
    blocked_providers: form.blockedProviders,
  };
}
