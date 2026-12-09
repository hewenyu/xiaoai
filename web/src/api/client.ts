import type { Group, GroupPayload, LivePools, LogEntry, RefreshSummary, Settings, SettingsUpdate } from "./types";

export type Transport = (url: string, init: RequestInit) => Promise<Response>;

export const STATUS_UNAUTHORIZED = 401;
const STATUS_NETWORK_FAILURE = 0;
const CODE_NETWORK = "network_error";
const CODE_HTTP = "http_error";

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
  }
}

export interface ApiClient {
  getSettings(): Promise<Settings>;
  updateSettings(update: SettingsUpdate): Promise<Settings>;
  listGroups(): Promise<Group[]>;
  createGroup(payload: GroupPayload): Promise<Group>;
  replaceGroup(id: number, payload: GroupPayload): Promise<Group>;
  deleteGroup(id: number): Promise<void>;
  blockProvider(groupId: number, provider: string): Promise<Group>;
  refresh(): Promise<RefreshSummary>;
  livePools(): Promise<LivePools>;
  clearCooldown(key: string): Promise<boolean>;
  listLogs(): Promise<LogEntry[]>;
}

export interface ClientOptions {
  /** 管理 API 的根，如 `http://127.0.0.1:8090/admin/api`；末尾的 `/` 会去掉。 */
  baseUrl: string;
  password: string;
  /** 发请求的函数，缺省是全局 `fetch`。 */
  transport?: Transport;
}

interface ErrorBody {
  error?: { code?: string; message?: string };
}

async function readError(response: Response): Promise<ApiError> {
  let body: ErrorBody = {};
  try {
    body = (await response.json()) as ErrorBody;
  } catch {
    body = {};
  }
  return new ApiError(
    response.status,
    body.error?.code ?? CODE_HTTP,
    body.error?.message ?? `管理 API 返回 HTTP ${response.status}`,
  );
}

export function createClient(options: ClientOptions): ApiClient {
  const base = options.baseUrl.trim().replace(/\/+$/, "");
  const transport: Transport = options.transport ?? ((url, init) => fetch(url, init));

  async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
    const headers: Record<string, string> = { Authorization: `Bearer ${options.password}` };
    const init: RequestInit = { method, headers };
    if (body !== undefined) {
      headers["Content-Type"] = "application/json";
      init.body = JSON.stringify(body);
    }
    let response: Response;
    try {
      response = await transport(`${base}${path}`, init);
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause);
      throw new ApiError(STATUS_NETWORK_FAILURE, CODE_NETWORK, `连不上管理 API（${base}）：${reason}`);
    }
    if (!response.ok) throw await readError(response);
    return (await response.json()) as T;
  }

  return {
    getSettings: () => call<Settings>("GET", "/settings"),
    updateSettings: (update) => call<Settings>("PUT", "/settings", update),
    listGroups: async () => (await call<{ groups: Group[] }>("GET", "/groups")).groups,
    createGroup: (payload) => call<Group>("POST", "/groups", payload),
    replaceGroup: (id, payload) => call<Group>("PUT", `/groups/${id}`, payload),
    deleteGroup: async (id) => {
      await call<{ deleted: boolean }>("DELETE", `/groups/${id}`);
    },
    blockProvider: (groupId, provider) => call<Group>("POST", `/groups/${groupId}/block-provider`, { provider }),
    refresh: () => call<RefreshSummary>("POST", "/refresh"),
    livePools: () => call<LivePools>("GET", "/pools/live"),
    clearCooldown: async (key) =>
      (await call<{ cleared: boolean }>("DELETE", `/cooldowns?key=${encodeURIComponent(key)}`)).cleared,
    listLogs: async () => (await call<{ logs: LogEntry[] }>("GET", "/logs")).logs,
  };
}
