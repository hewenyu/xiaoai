import type { UtcWindow } from "../utils/schedule";

export type Protocol = "messages" | "responses" | "both";
export type PriceMode = "blended" | "strict";

export interface Settings {
  fee_multiplier: number;
  poll_interval_sec: number;
  allow_null_telemetry: boolean;
  sticky_ttl_sec: number;
  has_openrouter_api_key: boolean;
  openrouter_api_key_masked: string;
  refresh_error?: string;
}

export interface SettingsUpdate {
  openrouter_api_key?: string;
  fee_multiplier?: number;
  poll_interval_sec?: number;
  allow_null_telemetry?: boolean;
  sticky_ttl_sec?: number;
}

export interface ModelCandidate {
  model_id: string;
  tier: number;
}

export interface Filters {
  min_context_length?: number;
  allowed_quantizations?: string[];
  tools_quantizations?: string[];
  min_uptime?: number;
  max_ttft_p90_ms?: number;
  min_throughput_p90_tps?: number;
}

export interface Schedule extends UtcWindow {
  valid_from?: number;
  valid_until?: number;
  grace_buffer_sec?: number;
  windows?: UtcWindow[];
}

/** `PUT /admin/api/groups/{id}` 整体替换记录：请求体必须带齐这里的每个字段。 */
export interface GroupPayload {
  alias: string;
  protocol: Protocol;
  enabled: boolean;
  baseline_prompt_1m: number;
  baseline_completion_1m: number;
  max_discount_ratio: number;
  price_mode: PriceMode;
  failover_ttft_ms: number;
  cooldown_sec: number;
  models: ModelCandidate[];
  filters: Filters;
  schedule: Schedule;
  blocked_providers: string[];
}

export interface Group extends GroupPayload {
  id: number;
  updated_at: number;
  refresh_error?: string;
}

export interface PoolEntry {
  rank: number;
  key: string;
  model_id: string;
  tier: number;
  provider_tag: string;
  provider_name: string;
  quantization: string;
  real_prompt_1m: number;
  real_completion_1m: number;
  weighted_discount_ratio: number;
  has_complete_telemetry: boolean;
  latency_p90_ms: number | null;
  throughput_p90: number | null;
  closing_in_sec: number | null;
  cooling_down: boolean;
  cooldown_remaining_sec: number;
  cooldown_reason: string;
}

export interface RejectedEndpoint {
  model_id: string;
  tier: number;
  provider_tag: string;
  provider_name: string;
  quantization: string;
  reason: string;
  detail: string;
}

export interface FetchError {
  model_id: string;
  error: string;
}

export interface Pool {
  group_id: number;
  alias: string;
  protocol: Protocol;
  price_mode: PriceMode;
  enabled: boolean;
  schedule_active: boolean;
  config_error: string;
  entries: PoolEntry[];
  rejected: RejectedEndpoint[];
  fetch_errors: FetchError[];
}

export interface Cooldown {
  id: string;
  key: string;
  until: string;
  remaining_sec: number;
  reason: string;
}

export interface LivePools {
  compiled_at: string | null;
  next_wake_at: string | null;
  next_poll_at: string | null;
  poll_interval_sec: number;
  now: string;
  pools: Pool[];
  cooldowns: Cooldown[];
}

export interface RefreshSummary {
  refresh_error?: string;
}

export interface LogEntry {
  time: string;
  request_id: string;
  group_alias: string;
  protocol: string;
  model_id: string;
  provider_tag: string;
  quantization: string;
  outcome: string;
  error: string;
  status_code: number;
  attempts: number;
  hop: number;
  discount_ratio: number;
  stream: boolean;
  ttft_ms: number;
  duration_ms: number;
  prompt_tokens: number;
  completion_tokens: number;
}
