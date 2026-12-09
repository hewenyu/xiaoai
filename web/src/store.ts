import { batch, signal, UrlScheme } from "nsh";
import { type ApiClient, ApiError, createClient, STATUS_UNAUTHORIZED } from "./api/client";
import type { Group, GroupPayload, LivePools, LogEntry, Settings, SettingsUpdate } from "./api/types";

const ADMIN_MOUNT_PATH = "/admin";
const ADMIN_API_PATH = "/admin/api";
const LOCAL_API_BASE = `http://127.0.0.1:8090${ADMIN_API_PATH}`;
const MS_PER_SECOND = 1000;

export type AuthState = "locked" | "checking" | "ready";

function parseUrl(text: string): URL | null {
  try {
    return new URL(text);
  } catch {
    return null;
  }
}

/** 页面挂在 `/admin/` 下时取同源的 `/admin/api`，否则取本机联调地址。 */
export function defaultApiBase(): string {
  const page = parseUrl(UrlScheme.url() ?? "");
  if (page && /^https?:$/.test(page.protocol) && page.pathname.startsWith(ADMIN_MOUNT_PATH)) {
    return `${page.origin}${ADMIN_API_PATH}`;
  }
  return LOCAL_API_BASE;
}

const auth = signal<AuthState>("locked");
const authFailure = signal<string | null>(null);
const apiBase = signal(defaultApiBase());
const settings = signal<Settings | null>(null);
const groups = signal<Group[]>([]);
const live = signal<LivePools | null>(null);
const liveReceivedAt = signal(0);
const logs = signal<LogEntry[]>([]);
const now = signal(Date.now());
const refreshing = signal(false);
const notice = signal<string | null>(null);

let client: ApiClient | null = null;
let session = 0;
let dashboardLoad = 0;

export const authState = () => auth();
export const authError = () => authFailure();
export const currentApiBase = () => apiBase();
export const currentSettings = () => settings();
export const allGroups = () => groups();
export const livePools = () => live();
export const requestLogs = () => logs();
export const isRefreshing = () => refreshing();
export const currentNotice = () => notice();

export function dismissNotice() {
  notice.set(null);
}

/** 让倒计时每秒走一格；返回停止函数。 */
export function startClock(): () => void {
  now.set(Date.now());
  const timer = setInterval(() => now.set(Date.now()), MS_PER_SECOND);
  return () => clearInterval(timer);
}

/** 收到看板快照之后过去的秒数（随时钟变化）。 */
export const secondsSinceSnapshot = () => Math.max(0, (now() - liveReceivedAt()) / MS_PER_SECOND);

/** 把快照里"还剩多少秒"的值换算到此刻，不小于 0。 */
export const remainingNow = (secondsAtSnapshot: number) => Math.max(0, secondsAtSnapshot - secondsSinceSnapshot());

/**
 * 距下次轮询的秒数：用服务器的 `now` 和 `next_poll_at` 求差，再减去收到快照后过去的时间，
 * 所以不受本机时钟偏差影响。不轮询时是 `null`。
 */
export function secondsUntilNextPoll(): number | null {
  const snapshot = live();
  if (!snapshot?.next_poll_at) return null;
  const atSnapshot = (Date.parse(snapshot.next_poll_at) - Date.parse(snapshot.now)) / MS_PER_SECOND;
  return remainingNow(atSnapshot);
}

function lock(reason: string | null) {
  session += 1;
  client = null;
  batch(() => {
    auth.set("locked");
    authFailure.set(reason);
    settings.set(null);
    groups.set([]);
    live.set(null);
    logs.set([]);
    refreshing.set(false);
    notice.set(null);
  });
}

function activeClient(): ApiClient {
  if (!client) throw new ApiError(STATUS_UNAUTHORIZED, "unauthorized", "尚未登录");
  return client;
}

const messageOf = (error: unknown) => (error instanceof Error ? error.message : String(error));

/**
 * 执行一次管理 API 调用。`401` 时退回锁屏并返回 `undefined`；登出或重新登录之后才返回的结果
 * 也返回 `undefined`。其他错误原样抛出。
 */
async function request<T>(task: (api: ApiClient) => Promise<T>): Promise<T | undefined> {
  const startedIn = session;
  try {
    const result = await task(activeClient());
    return startedIn === session ? result : undefined;
  } catch (error) {
    if (startedIn !== session) return undefined;
    if (error instanceof ApiError && error.status === STATUS_UNAUTHORIZED) {
      lock("鉴权失败：管理密码已失效或不正确，请重新登录。");
      return undefined;
    }
    throw error;
  }
}

async function reportFailure<T>(action: string, task: () => Promise<T>): Promise<T | undefined> {
  try {
    return await task();
  } catch (error) {
    notice.set(`${action}失败：${messageOf(error)}`);
    return undefined;
  }
}

function putGroup(group: Group) {
  groups.update((list) =>
    list.some((item) => item.id === group.id)
      ? list.map((item) => (item.id === group.id ? group : item))
      : [...list, group],
  );
}

function reportRefreshError(refreshError: string | undefined) {
  if (refreshError) notice.set(`路由表刷新出错：${refreshError}`);
}

/** 路由组里 `PUT` 要带齐的全部字段，去掉只读的 `id`、`updated_at`。 */
export function payloadOf(group: Group): GroupPayload {
  return {
    alias: group.alias,
    protocol: group.protocol,
    enabled: group.enabled,
    baseline_prompt_1m: group.baseline_prompt_1m,
    baseline_completion_1m: group.baseline_completion_1m,
    max_discount_ratio: group.max_discount_ratio,
    price_mode: group.price_mode,
    failover_ttft_ms: group.failover_ttft_ms,
    cooldown_sec: group.cooldown_sec,
    models: group.models,
    filters: group.filters,
    schedule: group.schedule,
    blocked_providers: group.blocked_providers,
  };
}

/** 用 `GET /settings` 验证密码；通过后载入路由组和看板。 */
export async function login(password: string, base: string) {
  const startedIn = ++session;
  const candidate = createClient({ baseUrl: base, password });
  batch(() => {
    auth.set("checking");
    authFailure.set(null);
    apiBase.set(base);
  });
  try {
    const loaded = await candidate.getSettings();
    if (startedIn !== session) return;
    client = candidate;
    batch(() => {
      settings.set(loaded);
      auth.set("ready");
    });
  } catch (error) {
    if (startedIn !== session) return;
    const unauthorized = error instanceof ApiError && error.status === STATUS_UNAUTHORIZED;
    batch(() => {
      auth.set("locked");
      authFailure.set(unauthorized ? "管理密码不正确。" : messageOf(error));
    });
    return;
  }
  await Promise.all([loadGroups(), refreshDashboard()]);
}

export function logout() {
  lock(null);
}

export async function refreshDashboard() {
  const load = ++dashboardLoad;
  await reportFailure("载入看板", async () => {
    const loaded = await request((api) => Promise.all([api.livePools(), api.listLogs()]));
    if (!loaded || load !== dashboardLoad) return;
    batch(() => {
      live.set(loaded[0]);
      liveReceivedAt.set(Date.now());
      now.set(Date.now());
      logs.set(loaded[1]);
    });
  });
}

/** `POST /refresh` 重新拉取 OpenRouter 端点，然后重新载入看板。 */
export async function forceRefresh() {
  if (refreshing()) return;
  refreshing.set(true);
  await reportFailure("强制刷新", async () => {
    const summary = await request((api) => api.refresh());
    reportRefreshError(summary?.refresh_error);
  });
  await refreshDashboard();
  refreshing.set(false);
}

export async function clearCooldown(key: string) {
  await reportFailure("解除冷却", () => request((api) => api.clearCooldown(key)));
  await refreshDashboard();
}

export async function blockProvider(groupId: number, provider: string) {
  await reportFailure("拉黑供应商", async () => {
    const updated = await request((api) => api.blockProvider(groupId, provider));
    if (!updated) return;
    putGroup(updated);
    reportRefreshError(updated.refresh_error);
  });
  await refreshDashboard();
}

export async function loadGroups(): Promise<Group[] | undefined> {
  return reportFailure("载入路由组", async () => {
    const loaded = await request((api) => api.listGroups());
    if (loaded) groups.set(loaded);
    return loaded;
  });
}

/**
 * 启停一个路由组。先把开关拨到新位置，再取最新的完整记录，只改 `enabled` 后整体 `PUT`；
 * 失败时列表回到服务器的状态。
 */
export async function setGroupEnabled(id: number, enabled: boolean) {
  groups.update((list) => list.map((item) => (item.id === id ? { ...item, enabled } : item)));
  try {
    const latest = (await request((api) => api.listGroups()))?.find((item) => item.id === id);
    if (!latest) return;
    const updated = await request((api) => api.replaceGroup(id, { ...payloadOf(latest), enabled }));
    if (!updated) return;
    putGroup(updated);
    reportRefreshError(updated.refresh_error);
  } catch (error) {
    notice.set(`${enabled ? "启用" : "停用"}路由组失败：${messageOf(error)}`);
    await loadGroups();
  }
}

/** 创建（`id` 为 `null`）或整体替换路由组。校验失败等错误抛给表单显示。 */
export async function saveGroup(id: number | null, payload: GroupPayload): Promise<Group | undefined> {
  const saved = await request((api) => (id === null ? api.createGroup(payload) : api.replaceGroup(id, payload)));
  if (!saved) return undefined;
  putGroup(saved);
  reportRefreshError(saved.refresh_error);
  void refreshDashboard();
  return saved;
}

export async function deleteGroup(id: number) {
  await reportFailure("删除路由组", async () => {
    await request((api) => api.deleteGroup(id));
    groups.update((list) => list.filter((item) => item.id !== id));
  });
  await refreshDashboard();
}

/** 保存全局设置。校验失败等错误抛给表单显示。 */
export async function saveSettings(update: SettingsUpdate): Promise<Settings | undefined> {
  const saved = await request((api) => api.updateSettings(update));
  if (!saved) return undefined;
  settings.set(saved);
  void refreshDashboard();
  return saved;
}
