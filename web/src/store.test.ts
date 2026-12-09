import { beforeEach, describe, expect, test } from "nsh/test";
import { API, type FakeBackend, PASSWORD } from "../testing/fakeBackend";
import { seededBackend } from "../testing/fixtures";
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
  login,
  logout,
  refreshDashboard,
  requestLogs,
} from "./store";

const LOCAL = "http://127.0.0.1:8090/admin/api";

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

describe("管理 API 地址", () => {
  test("挂在 /admin 下的 http(s) 页面取同源的 /admin/api", () => {
    expect(apiBaseFor("https://arbiter.example.com/admin/")).toBe("https://arbiter.example.com/admin/api");
    expect(apiBaseFor("http://localhost:18931/admin?x=1")).toBe("http://localhost:18931/admin/api");
  });

  test("其他页面地址取本机联调地址", () => {
    expect(apiBaseFor("http://localhost:5173/")).toBe(LOCAL);
    expect(apiBaseFor("file:///app/index.html")).toBe(LOCAL);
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
