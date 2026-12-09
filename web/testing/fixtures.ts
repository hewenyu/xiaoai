import type { GroupPayload, LogEntry, PoolEntry } from "../src/api/types";
import { FakeBackend } from "./fakeBackend";

/** 浏览器时钟的起点。服务器的 `now` 故意比它快 73 分 20 秒，用来验证倒计时不依赖本机时钟。 */
export const CLIENT_START = Date.UTC(2026, 11, 8, 4, 0, 0);
export const SERVER_START = CLIENT_START + 4_400_000;
export const SECONDS_TO_NEXT_POLL = 42;

export const KEY_DEEPINFRA = "deepseek/deepseek-chat|deepinfra/fp8|fp8";
export const KEY_NOVITA = "deepseek/deepseek-chat|novita|fp8";
export const KEY_SONNET = "anthropic/claude-sonnet-4|bedrock|unknown";

const entry = (overrides: Partial<PoolEntry> & Pick<PoolEntry, "key" | "model_id" | "provider_tag">): PoolEntry => ({
  rank: 0,
  tier: 1,
  provider_name: overrides.provider_tag,
  quantization: "fp8",
  real_prompt_1m: 0.2954,
  real_completion_1m: 1.1605,
  weighted_discount_ratio: 0.28,
  has_complete_telemetry: true,
  latency_p90_ms: 820,
  throughput_p90: 61.5,
  closing_in_sec: null,
  cooling_down: false,
  cooldown_remaining_sec: 0,
  cooldown_reason: "",
  ...overrides,
});

export const CHEAP_GROUP: GroupPayload = {
  alias: "sonnet-cheap",
  protocol: "messages",
  enabled: true,
  baseline_prompt_1m: 3,
  baseline_completion_1m: 15,
  max_discount_ratio: 0.5,
  price_mode: "blended",
  failover_ttft_ms: 2500,
  cooldown_sec: 90,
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
    grace_buffer_sec: 30,
    valid_from: Date.UTC(2026, 11, 1) / 1000,
    windows: [
      { utc_days: ["sunday"], utc_start: 2200, utc_end: 2400 },
      { utc_days: ["monday"], utc_start: 0, utc_end: 200 },
    ],
  },
  blocked_providers: ["sketchy-gpu"],
};

const log = (overrides: Partial<LogEntry> & Pick<LogEntry, "request_id">): LogEntry => ({
  time: new Date(SERVER_START - 5000).toISOString(),
  group_alias: "sonnet-cheap",
  protocol: "messages",
  model_id: "deepseek/deepseek-chat",
  provider_tag: "deepinfra/fp8",
  quantization: "fp8",
  outcome: "success",
  error: "",
  status_code: 200,
  attempts: 1,
  hop: 0,
  discount_ratio: 0.28,
  stream: true,
  ttft_ms: 640,
  duration_ms: 5210,
  prompt_tokens: 1820,
  completion_tokens: 412,
  ...overrides,
});

/** 一个路由组 `sonnet-cheap`：三个入池端点（其中一个在冷却）、一个超红线被淘汰的端点和三条流水。 */
export function seededBackend(): FakeBackend {
  const backend = new FakeBackend(SERVER_START, SECONDS_TO_NEXT_POLL);
  backend.addGroup(CHEAP_GROUP, {
    entries: [
      entry({ key: KEY_DEEPINFRA, model_id: "deepseek/deepseek-chat", provider_tag: "deepinfra/fp8", provider_name: "DeepInfra", closing_in_sec: 3725 }),
      entry({
        key: KEY_SONNET,
        model_id: "anthropic/claude-sonnet-4",
        provider_tag: "bedrock",
        provider_name: "Amazon Bedrock",
        tier: 2,
        quantization: "unknown",
        real_prompt_1m: 1.4243,
        real_completion_1m: 7.1213,
        weighted_discount_ratio: 0.475,
        has_complete_telemetry: false,
        latency_p90_ms: null,
        throughput_p90: null,
      }),
      entry({
        key: KEY_NOVITA,
        model_id: "deepseek/deepseek-chat",
        provider_tag: "novita",
        provider_name: "Novita",
        real_prompt_1m: 0.3376,
        real_completion_1m: 1.3293,
        weighted_discount_ratio: 0.32,
      }),
    ],
    rejected: [
      {
        model_id: "anthropic/claude-sonnet-4",
        tier: 2,
        provider_tag: "anthropic",
        provider_name: "Anthropic",
        quantization: "unknown",
        reason: "above_red_line",
        detail: "含费加权成本 28.485，红线 13.5",
      },
    ],
  });
  backend.coolDown(KEY_NOVITA, 75, "ttft_timeout");
  backend.logs = [
    log({ request_id: "req-3", hop: 2, attempts: 3, model_id: "anthropic/claude-sonnet-4", provider_tag: "bedrock", quantization: "unknown", discount_ratio: 0.475, ttft_ms: 2890 }),
    log({ request_id: "req-2", outcome: "empty_pool", error: "路由组不在生效时间窗内", status_code: 503, attempts: 0, model_id: "", provider_tag: "", quantization: "", discount_ratio: 0, ttft_ms: 0, duration_ms: 1, prompt_tokens: 0, completion_tokens: 0 }),
    log({ request_id: "req-1" }),
  ];
  return backend;
}
