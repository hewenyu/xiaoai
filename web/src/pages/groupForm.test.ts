import { describe, expect, test } from "nsh/test";
import type { Group } from "../api/types";
import {
  emptyForm,
  formOf,
  newModelRow,
  payloadOfForm,
  QUANTIZATIONS,
  rezone,
  utcWindowsOf,
  validateForm,
} from "./groupForm";

const UTC_PLUS_8 = 480;

const STORED: Group = {
  id: 7,
  updated_at: 1_796_000_000,
  alias: "sonnet-cheap",
  protocol: "messages",
  enabled: false,
  baseline_prompt_1m: 3,
  baseline_completion_1m: 15,
  max_discount_ratio: 0.45,
  price_mode: "strict",
  failover_ttft_ms: 1800,
  cooldown_sec: 0,
  models: [
    { model_id: "deepseek/deepseek-chat", tier: 1 },
    { model_id: "anthropic/claude-sonnet-4", tier: 2 },
  ],
  filters: {
    min_context_length: 64000,
    allowed_quantizations: ["fp8", "unknown"],
    tools_quantizations: ["fp8"],
    min_uptime: 97.5,
    max_ttft_p90_ms: 4000,
    min_throughput_p90_tps: 20,
  },
  schedule: {
    valid_from: Date.UTC(2026, 11, 1) / 1000,
    valid_until: Date.UTC(2027, 0, 1) / 1000,
    grace_buffer_sec: 0,
    utc_days: ["monday", "tuesday", "sunday"],
    utc_start: 0,
    utc_end: 2400,
    windows: [
      { utc_days: ["sunday"], utc_start: 2200, utc_end: 2400 },
      { utc_days: ["monday"], utc_start: 0, utc_end: 200 },
    ],
  },
  blocked_providers: ["sketchy-gpu", "deepinfra/fp8"],
};

const { id: _id, updated_at: _updatedAt, ...STORED_PAYLOAD } = STORED;

describe("路由组表单", () => {
  test("没改动的表单保存出的请求体和原记录逐字段相同", () => {
    for (const offset of [UTC_PLUS_8, -480, 0, 330]) {
      const form = formOf(STORED, offset);
      expect(validateForm(form)).toEqual({});
      expect(payloadOfForm(form)).toEqual(STORED_PAYLOAD);
    }
  });

  test("按 UTC+8 打开时，跨零点的两段显示成一个本地窗口", () => {
    const form = formOf(STORED, UTC_PLUS_8);
    expect(form.windows.map(({ days, start, end }) => ({ days, start, end }))).toEqual([
      { days: ["monday"], start: "06:00", end: "10:00" },
    ]);
    expect(form.validFrom).toBe("2026-12-01 08:00");
  });

  test("换时区不改变保存的 UTC 窗口和起止时刻", () => {
    const moved = rezone(formOf(STORED, UTC_PLUS_8), -480);
    expect(moved.windows.map(({ days, start, end }) => ({ days, start, end }))).toEqual([
      { days: ["sunday"], start: "14:00", end: "18:00" },
    ]);
    expect(moved.validFrom).toBe("2026-11-30 16:00");
    expect(payloadOfForm(moved)).toEqual(STORED_PAYLOAD);
  });

  test("清空的阈值、精度和时间窗从请求体里去掉", () => {
    const form = {
      ...formOf(STORED, UTC_PLUS_8),
      minContextLength: "",
      minUptime: "",
      maxTtftP90Ms: "0",
      minThroughputP90Tps: "",
      allowedQuantizations: [],
      toolsQuantizations: [],
      validFrom: "",
      validUntil: "",
      windows: [],
    };
    const payload = payloadOfForm(form);
    expect(payload.filters).toEqual({});
    expect(payload.schedule).toEqual({
      grace_buffer_sec: 0,
      utc_days: ["monday", "tuesday", "sunday"],
      utc_start: 0,
      utc_end: 2400,
    });
  });

  test("表单不认识的量化精度保存时不丢", () => {
    const stored: Group = { ...STORED, filters: { allowed_quantizations: ["fp8", "fp2"] } };
    expect(payloadOfForm(formOf(stored, 0)).filters.allowed_quantizations).toEqual(["fp8", "fp2"]);
  });

  test("后端有而表单不认识的 filters、schedule 字段保存时原样带回", () => {
    const filters = { ...STORED.filters, max_price_spread: 1.5 };
    const schedule = { ...STORED.schedule, timezone_hint: "Asia/Shanghai" };
    const stored: Group = { ...STORED, filters, schedule };
    const payload = payloadOfForm(formOf(stored, UTC_PLUS_8));
    expect(payload.filters).toEqual(filters);
    expect(payload.schedule).toEqual(schedule);
  });

  test("新表单带后端的默认值，缺的必填项逐个报出", () => {
    const form = emptyForm(UTC_PLUS_8);
    expect(form.ratio).toBe("0.5");
    expect(form.failoverTtftMs).toBe("2500");
    expect(form.cooldownSec).toBe("90");
    expect(form.graceBufferSec).toBe("15");
    expect(Object.keys(validateForm(form)).sort()).toEqual(
      ["alias", "baselineCompletion", "baselinePrompt", `model-${form.models[0].key}`].sort(),
    );
  });

  test("越界的数值、重复的模型和填错的时间窗各有说明", () => {
    const base = formOf(STORED, 0);
    const duplicate = { ...newModelRow(), modelId: "deepseek/deepseek-chat" };
    const badTier = { ...newModelRow(), modelId: "openai/gpt-5", tier: "0" };
    const form = {
      ...base,
      ratio: "1.2",
      failoverTtftMs: "0",
      cooldownSec: "1.5",
      minUptime: "101",
      graceBufferSec: "3601",
      validFrom: "2026-12-08 08:00",
      validUntil: "2026-12-08 08:00",
      models: [...base.models, duplicate, badTier],
      windows: [{ key: 9001, days: [], start: "06:00", end: "10:00" }, { key: 9002, days: ["monday" as const], start: "6点", end: "10:00" }],
    };
    const errors = validateForm(form);
    expect(Object.keys(errors).sort()).toEqual(
      [
        "ratio",
        "failoverTtftMs",
        "cooldownSec",
        "minUptime",
        "graceBufferSec",
        "validUntil",
        `model-${duplicate.key}`,
        `model-${badTier.key}`,
        "window-9001",
        "window-9002",
      ].sort(),
    );
    expect(errors[`model-${duplicate.key}`]).toBe("这个模型已经在列表里。");
    expect(errors["window-9001"]).toBe("至少勾选一天。");
    expect(utcWindowsOf(form)).toBeNull();
  });

  test("模型 ID 必须是一段 author/slug，不含空白", () => {
    const base = formOf(STORED, 0);
    const rows = ["deepseek", "a/b/c", "a/ b"].map((modelId) => ({ ...newModelRow(), modelId }));
    const errors = validateForm({ ...base, models: rows });
    for (const row of rows) {
      expect(errors[`model-${row.key}`]).toBe("模型 ID 写成 author/slug，如 deepseek/deepseek-chat。");
    }
  });

  test("别名按 UTF-8 计不超过 128 字节，冷却时长不超过 86400 秒", () => {
    const base = formOf(STORED, 0);
    expect(validateForm({ ...base, alias: "路".repeat(42), cooldownSec: "86400" })).toEqual({});
    const errors = validateForm({ ...base, alias: "路".repeat(43), cooldownSec: "86401" });
    expect(errors.alias).toBe("别名不超过 128 字节。");
    expect(errors.cooldownSec).toBe("填 0 到 86400 之间的整数。");
  });
});

test("量化选项包含 OpenRouter 的 nvfp4 和 mxfp4", () => {
  expect(QUANTIZATIONS).toContain("nvfp4");
  expect(QUANTIZATIONS).toContain("mxfp4");
});
