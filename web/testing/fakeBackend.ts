import type { StubRequest, StubResponse } from "nsh/test";
import type {
  Cooldown,
  FetchError,
  Group,
  GroupPayload,
  LivePools,
  LogEntry,
  Pool,
  PoolEntry,
  RejectedEndpoint,
  Settings,
} from "../src/api/types";

export const API = "http://127.0.0.1:8090/admin/api";
export const PASSWORD = "correct-horse-battery";

const MASK = "****";

/** 端点目录里一个路由组的内容：`GET /pools/live` 据此和冷却、黑名单算出阶梯。 */
export interface PoolSeed {
  entries: PoolEntry[];
  rejected: RejectedEndpoint[];
  fetchErrors: FetchError[];
  scheduleActive: boolean;
  configError: string;
}

export interface RecordedCall {
  method: string;
  path: string;
  body: unknown;
}

interface Delay {
  route: string;
  ms: number;
  response?: StubResponse;
}

const json = (status: number, body: unknown): StubResponse => ({ status, body });
const failure = (status: number, code: string, message: string) => json(status, { error: { code, message } });

function maskKey(key: string): string {
  if (key === "") return "";
  if (key.length < 20) return MASK;
  return `${key.slice(0, 6)}${MASK}${key.slice(-4)}`;
}

/**
 * 进程内的管理 API 替身，行为对照 `internal/admin/handlers.go`：`PUT /groups/{id}` 整体替换，
 * 请求体里缺省的字段取默认值；密钥只出脱敏串；冷却键走查询参数。
 */
export class FakeBackend {
  nowMs: number;
  nextPollMs: number;
  compiledAtMs: number;
  openRouterKey = "sk-or-v1-0123456789abcdef";
  settings = { fee_multiplier: 1.055, poll_interval_sec: 60, allow_null_telemetry: false, sticky_ttl_sec: 300 };
  groups: Group[] = [];
  pools = new Map<number, PoolSeed>();
  cooldowns = new Map<string, { untilMs: number; reason: string }>();
  logs: LogEntry[] = [];
  calls: RecordedCall[] = [];
  refreshCount = 0;
  /** 设为 `true` 后每个请求都返回 `401`，模拟管理密码被改掉。 */
  rejectEveryone = false;
  private nextId = 1;
  private delays: Delay[] = [];

  constructor(nowMs: number, secondsToNextPoll: number) {
    this.nowMs = nowMs;
    this.compiledAtMs = nowMs - 18_000;
    this.nextPollMs = nowMs + secondsToNextPoll * 1000;
  }

  addGroup(payload: GroupPayload, pool?: Partial<PoolSeed>): Group {
    const group: Group = { ...payload, id: this.nextId++, updated_at: Math.floor(this.nowMs / 1000) };
    this.groups.push(group);
    this.pools.set(group.id, {
      entries: [],
      rejected: [],
      fetchErrors: [],
      scheduleActive: true,
      configError: "",
      ...pool,
    });
    return group;
  }

  coolDown(key: string, seconds: number, reason: string) {
    this.cooldowns.set(key, { untilMs: this.nowMs + seconds * 1000, reason });
  }

  callsTo(method: string, path: string): RecordedCall[] {
    return this.calls.filter((call) => call.method === method && call.path === path);
  }

  /**
   * 下一个 `method path` 请求（`path` 含查询串）在应用时钟上过 `ms` 毫秒才收到回应：
   * 给了 `response` 就回它，否则按收到请求时的状态处理。
   */
  delayNext(method: string, path: string, ms: number, response?: StubResponse) {
    this.delays.push({ route: `${method} ${path}`, ms, response });
  }

  get routes(): Record<string, (request: StubRequest) => StubResponse> {
    const handle = (request: StubRequest) => this.respond(request);
    return {
      [`GET ${API}/*`]: handle,
      [`POST ${API}/*`]: handle,
      [`PUT ${API}/*`]: handle,
      [`DELETE ${API}/*`]: handle,
    };
  }

  private settingsView(): Settings {
    return {
      ...this.settings,
      has_openrouter_api_key: this.openRouterKey !== "",
      openrouter_api_key_masked: maskKey(this.openRouterKey),
    };
  }

  private livePools(): LivePools {
    const iso = (ms: number) => new Date(ms).toISOString();
    const remaining = (key: string) => Math.ceil((this.cooldowns.get(key)!.untilMs - this.nowMs) / 1000);
    for (const [key, cooldown] of this.cooldowns) {
      if (cooldown.untilMs <= this.nowMs) this.cooldowns.delete(key);
    }
    const pools: Pool[] = this.groups.map((group) => {
      const seed = this.pools.get(group.id)!;
      const blocked = (entry: PoolEntry) =>
        group.blocked_providers.some(
          (slug) => slug === entry.provider_tag.toLowerCase() || slug === entry.provider_tag.split("/")[0].toLowerCase(),
        );
      const admitted = seed.entries.filter((entry) => !blocked(entry));
      const ready = admitted.filter((entry) => !this.cooldowns.has(entry.key));
      const cooling = admitted.filter((entry) => this.cooldowns.has(entry.key));
      return {
        group_id: group.id,
        alias: group.alias,
        protocol: group.protocol,
        price_mode: group.price_mode,
        enabled: group.enabled,
        schedule_active: seed.scheduleActive,
        config_error: seed.configError,
        entries: [
          ...ready.map((entry, index) => ({ ...entry, rank: index + 1 })),
          ...cooling.map((entry) => ({
            ...entry,
            rank: 0,
            cooling_down: true,
            cooldown_remaining_sec: remaining(entry.key),
            cooldown_reason: this.cooldowns.get(entry.key)!.reason,
          })),
        ],
        rejected: [
          ...seed.rejected,
          ...seed.entries.filter(blocked).map((entry) => ({
            model_id: entry.model_id,
            tier: entry.tier,
            provider_tag: entry.provider_tag,
            provider_name: entry.provider_name,
            quantization: entry.quantization,
            reason: "blocked_provider",
            detail: `供应商 ${entry.provider_tag} 在黑名单里`,
          })),
        ],
        fetch_errors: seed.fetchErrors,
      };
    });
    const cooldowns: Cooldown[] = [...this.cooldowns].map(([key, entry]) => ({
      id: btoa(key),
      key,
      until: iso(entry.untilMs),
      remaining_sec: remaining(key),
      reason: entry.reason,
    }));
    return {
      compiled_at: iso(this.compiledAtMs),
      next_wake_at: null,
      next_poll_at: iso(this.nextPollMs),
      poll_interval_sec: this.settings.poll_interval_sec,
      now: iso(this.nowMs),
      pools,
      cooldowns,
    };
  }

  private decodeGroup(body: Partial<GroupPayload>): GroupPayload {
    return {
      alias: "",
      protocol: "both",
      enabled: true,
      baseline_prompt_1m: 0,
      baseline_completion_1m: 0,
      max_discount_ratio: 0.5,
      price_mode: "blended",
      failover_ttft_ms: 2500,
      cooldown_sec: 90,
      models: [],
      filters: {},
      schedule: {},
      blocked_providers: [],
      ...body,
    };
  }

  private validate(payload: GroupPayload, id: number | null): StubResponse | null {
    if (payload.alias.trim() === "") return failure(400, "invalid_config", "配置不合法: alias 不能为空");
    if (!(payload.baseline_prompt_1m > 0)) {
      return failure(400, "invalid_config", `配置不合法: baseline_prompt_1m 必须大于 0，得到 ${payload.baseline_prompt_1m}`);
    }
    if (payload.models.length === 0) return failure(400, "invalid_config", "配置不合法: 候选模型列表不能为空");
    if (this.groups.some((group) => group.alias === payload.alias && group.id !== id)) {
      return failure(409, "alias_conflict", `alias ${payload.alias} 已被占用`);
    }
    return null;
  }

  private respond(request: StubRequest): StubResponse {
    const url = new URL(request.url);
    const path = `${url.pathname.slice(new URL(API).pathname.length)}${url.search}`;
    const body: unknown = request.body ? JSON.parse(request.body) : undefined;
    this.calls.push({ method: request.method, path, body });
    const at = this.delays.findIndex((item) => item.route === `${request.method} ${path}`);
    if (at < 0) return this.handle(request, url, body);
    const [delay] = this.delays.splice(at, 1);
    return { ...(delay.response ?? this.handle(request, url, body)), delay: delay.ms };
  }

  private handle(request: StubRequest, url: URL, body: unknown): StubResponse {
    const path = url.pathname.slice(new URL(API).pathname.length);

    if (this.rejectEveryone || request.headers.authorization !== `Bearer ${PASSWORD}`) {
      return failure(401, "unauthorized", "管理密码缺失或不正确");
    }

    const route = `${request.method} ${path}`;
    const groupMatch = /^\/groups\/(\d+)(\/block-provider)?$/.exec(path);
    const groupIndex = groupMatch ? this.groups.findIndex((group) => group.id === Number(groupMatch[1])) : -1;
    if (groupMatch && groupIndex < 0) return failure(404, "not_found", "路由组不存在");

    if (route === "GET /settings") return json(200, this.settingsView());
    if (route === "PUT /settings") {
      const { openrouter_api_key: key, ...rest } = body as Partial<FakeBackend["settings"]> & { openrouter_api_key?: string };
      if (key?.includes(MASK)) return failure(400, "invalid_config", "配置不合法: openrouter_api_key 不能含 ****");
      if (key?.trim()) this.openRouterKey = key.trim();
      this.settings = { ...this.settings, ...rest };
      this.refreshCount += 1;
      return json(200, this.settingsView());
    }
    if (route === "GET /groups") return json(200, { groups: this.groups });
    if (route === "POST /groups") {
      const payload = this.decodeGroup(body as Partial<GroupPayload>);
      return this.validate(payload, null) ?? json(201, this.addGroup(payload));
    }
    if (groupMatch && request.method === "PUT" && !groupMatch[2]) {
      const id = this.groups[groupIndex].id;
      const payload = this.decodeGroup(body as Partial<GroupPayload>);
      const invalid = this.validate(payload, id);
      if (invalid) return invalid;
      this.groups[groupIndex] = { ...payload, id, updated_at: Math.floor(this.nowMs / 1000) };
      return json(200, this.groups[groupIndex]);
    }
    if (groupMatch && request.method === "DELETE" && !groupMatch[2]) {
      this.pools.delete(this.groups[groupIndex].id);
      this.groups.splice(groupIndex, 1);
      return json(200, { deleted: true });
    }
    if (groupMatch && request.method === "POST" && groupMatch[2]) {
      const group = this.groups[groupIndex];
      const slug = String((body as { provider?: string }).provider ?? "").trim().toLowerCase();
      if (slug && !group.blocked_providers.includes(slug)) {
        this.groups[groupIndex] = { ...group, blocked_providers: [...group.blocked_providers, slug] };
      }
      return json(200, this.groups[groupIndex]);
    }
    if (route === "POST /refresh") {
      this.refreshCount += 1;
      this.compiledAtMs = this.nowMs;
      this.nextPollMs = this.nowMs + this.settings.poll_interval_sec * 1000;
      return json(200, { compiled_at: new Date(this.nowMs).toISOString(), groups: this.groups.length });
    }
    if (route === "GET /pools/live") return json(200, this.livePools());
    if (route === "DELETE /cooldowns") {
      const key = url.searchParams.get("key");
      if (!key) return failure(400, "invalid_request", "缺少冷却键");
      return json(200, { cleared: this.cooldowns.delete(key) });
    }
    if (route === "GET /logs") return json(200, { logs: this.logs });
    return failure(404, "not_found", `${route} 不存在`);
  }
}
