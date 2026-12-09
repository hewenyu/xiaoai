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
export function apiBaseFor(pageUrl: string | null | undefined): string {
  const page = parseUrl(pageUrl ?? "");
  if (page && /^https?:$/.test(page.protocol) && page.pathname.startsWith(ADMIN_MOUNT_PATH)) {
    return `${page.origin}${ADMIN_API_PATH}`;
  }
  return LOCAL_API_BASE;
}

export const defaultApiBase = () => apiBaseFor(UrlScheme.url());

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
let groupsVersion = 0;
let groupsLoaded = false;
const groupSeq = new Map<number, number>();
const confirmedEnabled = new Map<number, boolean>();
const confirmedSeq = new Map<number, number>();
const pendingSeqs = new Map<number, Set<number>>();

export const authState = () => auth();
export const authError = () => authFailure();
export const currentApiBase = () => apiBase();
export const currentSettings = () => settings();
export const allGroups = () => groups();
export const livePools = () => live();
export const requestLogs = () => logs();
export const isRefreshing = () => refreshing();
export const currentNotice = () => notice();

/** 本会话按 `id` 改过这个路由组的次数；发起修改前后不相等，说明中途又有修改或删除。 */
export const groupRevision = (id: number) => groupSeq.get(id) ?? 0;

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
  groupsVersion += 1;
  groupsLoaded = false;
  confirmedEnabled.clear();
  confirmedSeq.clear();
  pendingSeqs.clear();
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

const messageOf = (error: unknown) => (error instanceof Error ? error.message : String(error));

/**
 * 用当前会话的客户端执行一次管理 API 调用。没登录时不发请求；服务器回 `401` 时退回锁屏。
 * 这两种情况，以及登出或重新登录之后才返回的结果和错误，都得到 `undefined`。其他错误原样抛出。
 */
async function request<T>(task: (api: ApiClient) => Promise<T>): Promise<T | undefined> {
  const api = client;
  if (!api) return undefined;
  const startedIn = session;
  try {
    const result = await task(api);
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
  const startedIn = session;
  try {
    return await task();
  } catch (error) {
    if (startedIn === session) notice.set(`${action}失败：${messageOf(error)}`);
    return undefined;
  }
}

function bumpGroup(id: number): number {
  groupsVersion += 1;
  const seq = groupRevision(id) + 1;
  groupSeq.set(id, seq);
  return seq;
}

function insertGroup(group: Group) {
  bumpGroup(group.id);
  confirmedEnabled.set(group.id, group.enabled);
  confirmedSeq.set(group.id, groupRevision(group.id));
  groups.update((list) =>
    list.some((item) => item.id === group.id)
      ? list.map((item) => (item.id === group.id ? group : item))
      : [...list, group],
  );
}

function replaceExistingGroup(group: Group) {
  bumpGroup(group.id);
  if (groups().some((item) => item.id === group.id)) confirmedEnabled.set(group.id, group.enabled);
  groups.update((list) => list.map((item) => (item.id === group.id ? group : item)));
}

function setLocalEnabled(id: number, enabled: boolean) {
  groups.update((list) => list.map((item) => (item.id === id ? { ...item, enabled } : item)));
}

function rollbackEnabled(id: number) {
  const baseline = confirmedEnabled.get(id);
  if (baseline !== undefined) setLocalEnabled(id, baseline);
}

const hasLatestPending = (id: number) => pendingSeqs.get(id)?.has(groupRevision(id)) ?? false;

function applyUpdatedGroup(id: number, seq: number, updated: Group): boolean {
  if (groupSeq.get(id) === seq) {
    replaceExistingGroup(updated);
    confirmedSeq.set(id, groupRevision(id));
    return true;
  }
  if (confirmedEnabled.has(id) && seq > (confirmedSeq.get(id) ?? 0)) {
    confirmedSeq.set(id, seq);
    confirmedEnabled.set(id, updated.enabled);
    groupsVersion += 1;
    if (!hasLatestPending(id)) {
      bumpGroup(id);
      setLocalEnabled(id, updated.enabled);
    }
  }
  return false;
}

async function tracked<T>(id: number, seq: number, task: () => Promise<T>): Promise<T> {
  const startedIn = session;
  const active = pendingSeqs.get(id) ?? new Set<number>();
  active.add(seq);
  pendingSeqs.set(id, active);
  try {
    return await task();
  } finally {
    const current = pendingSeqs.get(id);
    if (startedIn === session && current) {
      current.delete(seq);
      if (current.size === 0) pendingSeqs.delete(id);
    }
  }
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

/** 用 `GET /settings` 验证密码；通过后进入看板（看板自己载入数据），再载入路由组。 */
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
  await loadGroups();
}

export function logout() {
  lock(null);
}

/** 只有最后一次发起的载入能写看板或报错；被更新的快照取代的旧载入失败时不出横幅。 */
export async function refreshDashboard() {
  const load = ++dashboardLoad;
  const startedIn = session;
  try {
    const loaded = await request((api) => Promise.all([api.livePools(), api.listLogs()]));
    if (!loaded || load !== dashboardLoad) return;
    batch(() => {
      live.set(loaded[0]);
      liveReceivedAt.set(Date.now());
      now.set(Date.now());
      logs.set(loaded[1]);
    });
  } catch (error) {
    if (load === dashboardLoad && startedIn === session) notice.set(`载入看板失败：${messageOf(error)}`);
  }
}

/** `POST /refresh` 重新拉取 OpenRouter 端点，然后重新载入看板。 */
export async function forceRefresh() {
  if (refreshing()) return;
  const startedIn = session;
  refreshing.set(true);
  await reportFailure("强制刷新", async () => {
    const summary = await request((api) => api.refresh());
    reportRefreshError(summary?.refresh_error);
  });
  if (startedIn !== session) return;
  await refreshDashboard();
  if (startedIn !== session) return;
  refreshing.set(false);
}

export async function clearCooldown(key: string) {
  const startedIn = session;
  await reportFailure("解除冷却", () => request((api) => api.clearCooldown(key)));
  if (startedIn !== session) return;
  await refreshDashboard();
}

export async function blockProvider(groupId: number, provider: string) {
  const startedIn = session;
  const seq = bumpGroup(groupId);
  try {
    const updated = await tracked(groupId, seq, () => request((api) => api.blockProvider(groupId, provider)));
    if (!updated || startedIn !== session || !applyUpdatedGroup(groupId, seq, updated)) return;
    reportRefreshError(updated.refresh_error);
  } catch (error) {
    if (startedIn !== session || groupSeq.get(groupId) !== seq) return;
    notice.set(`拉黑供应商失败：${messageOf(error)}`);
    rollbackEnabled(groupId);
    return;
  }
  if (startedIn !== session) return;
  await refreshDashboard();
}

/**
 * 载入期间本会话改过路由组（新建、修改、删除、启停、拉黑）时，返回的旧列表不写回，只交给调用方；
 * 本会话还没写入过列表时重新载入一次。
 */
export async function loadGroups(): Promise<Group[] | undefined> {
  return reportFailure("载入路由组", async () => {
    const startedIn = session;
    const versionAtStart = groupsVersion;
    const loaded = await request((api) => api.listGroups());
    if (!loaded || startedIn !== session) return loaded;
    if (groupsVersion === versionAtStart) {
      groupsLoaded = true;
      const currentById = new Map(groups().map((item) => [item.id, item]));
      const loadedIds = new Set(loaded.map((item) => item.id));
      for (const id of [...confirmedEnabled.keys()]) if (!loadedIds.has(id)) confirmedEnabled.delete(id);
      for (const id of [...confirmedSeq.keys()]) if (!loadedIds.has(id)) confirmedSeq.delete(id);
      for (const group of loaded) {
        if (hasLatestPending(group.id)) {
          if (!confirmedEnabled.has(group.id)) confirmedEnabled.set(group.id, group.enabled);
          continue;
        }
        const confirmed = confirmedSeq.get(group.id) ?? 0;
        let cap = groupRevision(group.id);
        for (const seq of pendingSeqs.get(group.id) ?? []) {
          if (seq > confirmed && seq - 1 < cap) cap = seq - 1;
        }
        confirmedEnabled.set(group.id, group.enabled);
        confirmedSeq.set(group.id, cap);
      }
      groups.set(
        loaded.map((group) => {
          const local = hasLatestPending(group.id) ? currentById.get(group.id) : undefined;
          return local ? { ...group, enabled: local.enabled } : group;
        }),
      );
    } else if (!groupsLoaded) return loadGroups();
    return loaded;
  });
}

/**
 * 启停一个路由组。先把开关拨到新位置，再取最新的完整记录，只改 `enabled` 后整体 `PUT`；
 * 失败时开关回到服务器最近一次确认的位置。期间这个路由组又被启停、编辑、拉黑或删除时，这次的结果和报错作废。
 */
export async function setGroupEnabled(id: number, enabled: boolean) {
  const startedIn = session;
  if (!groups().some((item) => item.id === id)) return;
  const seq = bumpGroup(id);
  setLocalEnabled(id, enabled);
  try {
    await tracked(id, seq, async () => {
      const confirmedAtStart = confirmedSeq.get(id) ?? 0;
      const latest = (await request((api) => api.listGroups()))?.find((item) => item.id === id);
      if (!latest || startedIn !== session || groupSeq.get(id) !== seq) return;
      if ((confirmedSeq.get(id) ?? 0) === confirmedAtStart) confirmedEnabled.set(id, latest.enabled);
      const updated = await request((api) => api.replaceGroup(id, { ...payloadOf(latest), enabled }));
      if (!updated || startedIn !== session || !applyUpdatedGroup(id, seq, updated)) return;
      reportRefreshError(updated.refresh_error);
    });
  } catch (error) {
    if (startedIn !== session || groupSeq.get(id) !== seq) return;
    notice.set(`${enabled ? "启用" : "停用"}路由组失败：${messageOf(error)}`);
    bumpGroup(id);
    rollbackEnabled(id);
  }
}

/** 创建（`id` 为 `null`）或整体替换路由组。校验失败等错误抛给表单显示。 */
export async function saveGroup(id: number | null, payload: GroupPayload): Promise<Group | undefined> {
  const startedIn = session;
  if (id === null) {
    const created = await request((api) => api.createGroup(payload));
    if (!created || startedIn !== session) return undefined;
    insertGroup(created);
    reportRefreshError(created.refresh_error);
    void refreshDashboard();
    return created;
  }
  const seq = bumpGroup(id);
  let saved: Group | undefined;
  try {
    saved = await tracked(id, seq, () => request((api) => api.replaceGroup(id, payload)));
  } catch (error) {
    if (startedIn === session && groupSeq.get(id) === seq) rollbackEnabled(id);
    throw error;
  }
  if (!saved || startedIn !== session) return undefined;
  if (applyUpdatedGroup(id, seq, saved)) reportRefreshError(saved.refresh_error);
  void refreshDashboard();
  return saved;
}

/**
 * `DELETE /groups/{id}` 确认删掉之后才从列表里去掉；发出请求时就作废这个路由组在途的其他修改。
 * 没删掉时开关回到服务器最近一次确认的位置；之后这个路由组又被修改或删除时，这次的报错作废。
 */
export async function deleteGroup(id: number) {
  const startedIn = session;
  const seq = bumpGroup(id);
  try {
    const deleted = await tracked(id, seq, () => request((api) => api.deleteGroup(id)));
    if (startedIn !== session) return;
    if (!deleted) {
      if (groupSeq.get(id) === seq) rollbackEnabled(id);
      return;
    }
    bumpGroup(id);
    confirmedEnabled.delete(id);
    confirmedSeq.delete(id);
    pendingSeqs.delete(id);
    groups.update((list) => list.filter((item) => item.id !== id));
  } catch (error) {
    if (startedIn !== session || groupSeq.get(id) !== seq) return;
    notice.set(`删除路由组失败：${messageOf(error)}`);
    rollbackEnabled(id);
    return;
  }
  await refreshDashboard();
}

/** 保存全局设置。校验失败等错误抛给表单显示。 */
export async function saveSettings(update: SettingsUpdate): Promise<Settings | undefined> {
  const startedIn = session;
  const saved = await request((api) => api.updateSettings(update));
  if (!saved || startedIn !== session) return undefined;
  settings.set(saved);
  void refreshDashboard();
  return saved;
}
