import { afterAll, beforeEach, describe, expect, test } from "nsh/test";
import { API, type FakeBackend, PASSWORD } from "../testing/fakeBackend";
import { CHEAP_GROUP, seededBackend } from "../testing/fixtures";
import {
  allGroups,
  apiBaseFor,
  authError,
  authState,
  currentNotice,
  currentSettings,
  deleteGroup,
  forceRefresh,
  livePools,
  loadGroups,
  login,
  logout,
  refreshDashboard,
  requestLogs,
  saveGroup,
  setGroupEnabled,
} from "./store";

const LOCAL = "http://127.0.0.1:8090/admin/api";
const SLOW_MS = 100;
const SERVER_ERROR = { status: 500, body: { error: { code: "internal", message: "数据库写入失败" } } };
const originalFetch = globalThis.fetch;

let backend: FakeBackend;

/** 把全局 `fetch` 接到 `backend` 上，和 `open` 的 `network` 走同一套路由；`delay` 按真实时间等。 */
function connect(target: FakeBackend) {
  const route = target.routes[`GET ${API}/*`];
  globalThis.fetch = (async (url: string, init: RequestInit) => {
    const headers = Object.fromEntries(
      Object.entries((init.headers ?? {}) as Record<string, string>).map(([name, value]) => [name.toLowerCase(), value]),
    );
    const response = route({ method: init.method ?? "GET", url, headers, body: (init.body as string) ?? null });
    if (response.delay) await new Promise((resolve) => setTimeout(resolve, response.delay!));
    return new Response(JSON.stringify(response.body), { status: response.status ?? 200 });
  }) as typeof fetch;
}

async function signIn() {
  await login(PASSWORD, API);
  await refreshDashboard();
  expect(authState()).toBe("ready");
}

function expectCleared() {
  expect(allGroups()).toEqual([]);
  expect(livePools()).toBeNull();
  expect(requestLogs()).toEqual([]);
  expect(currentSettings()).toBeNull();
  expect(currentNotice()).toBeNull();
}

beforeEach(() => {
  logout();
  backend = seededBackend();
  connect(backend);
});

afterAll(() => {
  logout();
  globalThis.fetch = originalFetch;
});

const aliases = () => allGroups().map((group) => group.alias);

describe("管理 API 地址", () => {
  test("挂在 /admin 下的 http(s) 页面取同源的 /admin/api", () => {
    expect(apiBaseFor("https://arbiter.example.com/admin/")).toBe("https://arbiter.example.com/admin/api");
    expect(apiBaseFor("http://localhost:18931/admin?x=1")).toBe("http://localhost:18931/admin/api");
  });

  test("其他页面地址取本机联调地址", () => {
    expect(apiBaseFor("http://localhost:5173/")).toBe(LOCAL);
    expect(apiBaseFor("file:///app/index.html")).toBe(LOCAL);
    expect(apiBaseFor("file:///admin/index.html")).toBe(LOCAL);
    expect(apiBaseFor("")).toBe(LOCAL);
    expect(apiBaseFor(null)).toBe(LOCAL);
    expect(apiBaseFor(undefined)).toBe(LOCAL);
  });
});

describe("会话", () => {
  test("退出登录清空已载入的数据，之后的调用不发请求", async () => {
    await signIn();
    expect(allGroups().map((group) => group.alias)).toEqual(["sonnet-cheap"]);
    expect(livePools()?.pools).toHaveLength(1);
    expect(requestLogs().length).toBeGreaterThan(0);
    expect(currentSettings()?.fee_multiplier).toBe(1.055);

    logout();
    expectCleared();
    expect(authError()).toBeNull();

    const calls = backend.calls.length;
    await refreshDashboard();
    await forceRefresh();
    expect(backend.calls.length).toBe(calls);
    expect(authState()).toBe("locked");
    expect(authError()).toBeNull();
  });

  test("服务器回 401 时退回锁屏并清空数据", async () => {
    await signIn();
    backend.rejectEveryone = true;
    await forceRefresh();
    expect(authState()).toBe("locked");
    expect(authError()).toBe("鉴权失败：管理密码已失效或不正确，请重新登录。");
    expectCleared();
  });

  test("上一个会话的删除失败晚到，不删新会话的路由组也不报错", async () => {
    await signIn();
    backend.delayNext("DELETE", "/groups/1", 200, { status: 500, body: { error: { message: "磁盘满" } } });
    const pending = deleteGroup(1);
    logout();
    await signIn();

    await pending;
    expect(allGroups().map((group) => group.alias)).toEqual(["sonnet-cheap"]);
    expect(currentNotice()).toBeNull();
    expect(authState()).toBe("ready");
  });

  test("服务器回 deleted: false 时列表不变", async () => {
    await signIn();
    backend.delayNext("DELETE", "/groups/1", 0, { status: 200, body: { deleted: false } });
    await deleteGroup(1);
    expect(allGroups().map((group) => group.alias)).toEqual(["sonnet-cheap"]);
  });
});

describe("跨会话", () => {
  test("上一个会话晚到的路由组列表不写进新会话", async () => {
    await signIn();
    backend.delayNext("GET", "/groups", SLOW_MS, { status: 200, body: { groups: [] } });
    const pending = loadGroups();
    logout();
    await signIn();

    await pending;
    expect(aliases()).toEqual(["sonnet-cheap"]);
  });

  test("上一个会话晚到的刷新结果不在新会话报路由表错误", async () => {
    await signIn();
    backend.delayNext("POST", "/refresh", SLOW_MS, { status: 200, body: { refresh_error: "旧会话的错误" } });
    const pending = forceRefresh();
    logout();
    await signIn();

    await pending;
    expect(currentNotice()).toBeNull();
  });

  test("上一个会话晚到的 401 不把新会话退回锁屏", async () => {
    await signIn();
    backend.delayNext("GET", "/groups", SLOW_MS, { status: 401, body: { error: { code: "unauthorized", message: "未授权" } } });
    const pending = loadGroups();
    logout();
    await signIn();

    await pending;
    expect(authState()).toBe("ready");
    expect(authError()).toBeNull();
  });

  test("退出登录清掉横幅，未登录时的调用不写横幅", async () => {
    await signIn();
    backend.delayNext("GET", "/groups", 0, SERVER_ERROR);
    await loadGroups();
    expect(currentNotice()).toBe("载入路由组失败：数据库写入失败");

    logout();
    expect(currentNotice()).toBeNull();
    await refreshDashboard();
    expect(currentNotice()).toBeNull();
  });
});

describe("同一会话内的先后", () => {
  test("强制刷新在途时再调一次不重复发 /refresh", async () => {
    await signIn();
    backend.delayNext("POST", "/refresh", SLOW_MS);
    await Promise.all([forceRefresh(), forceRefresh()]);
    expect(backend.callsTo("POST", "/refresh")).toHaveLength(1);
  });

  test("连按启停开关时以最后一次为准", async () => {
    await signIn();
    backend.delayNext("GET", "/groups", SLOW_MS);
    const first = setGroupEnabled(1, false);
    const second = setGroupEnabled(1, true);
    await Promise.all([first, second]);

    expect(backend.groups[0].enabled).toBe(true);
    expect(allGroups()[0].enabled).toBe(true);
    expect(currentNotice()).toBeNull();
  });

  test("载入路由组途中新建的路由组不被晚到的旧列表抹掉", async () => {
    await signIn();
    backend.delayNext("GET", "/groups", SLOW_MS, { status: 200, body: { groups: [...backend.groups] } });
    const pending = loadGroups();
    const created = await saveGroup(null, { ...CHEAP_GROUP, alias: "haiku-night" });
    expect(created?.alias).toBe("haiku-night");

    expect((await pending)?.map((group) => group.alias)).toEqual(["sonnet-cheap"]);
    expect(aliases()).toEqual(["sonnet-cheap", "haiku-night"]);
  });

  test("被新快照取代的看板载入失败不出横幅", async () => {
    await signIn();
    backend.delayNext("GET", "/pools/live", SLOW_MS, SERVER_ERROR);
    const stale = refreshDashboard();
    const fresh = refreshDashboard();
    await Promise.all([stale, fresh]);

    expect(livePools()?.pools).toHaveLength(1);
    expect(currentNotice()).toBeNull();
  });
});
