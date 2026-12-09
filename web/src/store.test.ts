import { afterAll, beforeEach, describe, expect, test } from "nsh/test";
import { API, type FakeBackend, PASSWORD } from "../testing/fakeBackend";
import { CHEAP_GROUP, seededBackend } from "../testing/fixtures";
import {
  allGroups,
  apiBaseFor,
  authError,
  authState,
  blockProvider,
  currentNotice,
  currentSettings,
  deleteGroup,
  forceRefresh,
  groupRevision,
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

/** `GET /groups` 回一份开关仍为启用的旧快照，模拟读在先发的修改落库之前。 */
const staleGroups = () => ({ status: 200, body: { groups: backend.groups.map((group) => ({ ...group, enabled: true })) } });

/** 等到 `backend` 收到第 `count` 个 `method path` 请求。 */
async function untilCalled(method: string, path: string, count = 1) {
  while (backend.callsTo(method, path).length < count) await new Promise((resolve) => setTimeout(resolve, 1));
}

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

  test("载入路由组途中删掉的路由组不被晚到的旧列表加回", async () => {
    await signIn();
    backend.delayNext("GET", "/groups", SLOW_MS, { status: 200, body: { groups: [...backend.groups] } });
    const pending = loadGroups();
    await deleteGroup(1);
    await pending;
    expect(allGroups()).toEqual([]);
  });

  test("删除在途时发起的载入晚于删除返回，旧列表不写回", async () => {
    await signIn();
    backend.delayNext("DELETE", "/groups/1", SLOW_MS / 2);
    backend.delayNext("GET", "/groups", SLOW_MS, { status: 200, body: { groups: [...backend.groups] } });
    const deleting = deleteGroup(1);
    const pending = loadGroups();
    await deleting;
    expect(allGroups()).toEqual([]);
    await pending;
    expect(allGroups()).toEqual([]);
  });

  test("启停的 PUT 晚于下一次启停返回时，以下一次为准", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS);
    const first = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    await setGroupEnabled(1, true);
    await first;

    expect(backend.groups[0].enabled).toBe(true);
    expect(allGroups()[0].enabled).toBe(true);
  });

  test("被下一次启停取代的失败不出横幅", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS, SERVER_ERROR);
    const first = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    await setGroupEnabled(1, true);
    await first;

    expect(allGroups()[0].enabled).toBe(true);
    expect(currentNotice()).toBeNull();
  });

  test("载入路由组途中拨的开关不被晚到的旧列表拨回", async () => {
    await signIn();
    backend.delayNext("GET", "/groups", SLOW_MS, { status: 200, body: { groups: [...backend.groups] } });
    backend.delayNext("PUT", "/groups/1", SLOW_MS * 2);
    const pending = loadGroups();
    const toggling = setGroupEnabled(1, false);
    await pending;
    expect(allGroups()[0].enabled).toBe(false);

    await toggling;
    expect(allGroups()[0].enabled).toBe(false);
    expect(backend.groups[0].enabled).toBe(false);
  });

  test("启停取最新记录失败时开关回到原位，横幅报启停失败", async () => {
    await signIn();
    backend.delayNext("GET", "/groups", 0, SERVER_ERROR);
    await setGroupEnabled(1, false);

    expect(allGroups()[0].enabled).toBe(true);
    expect(currentNotice()).toBe("停用路由组失败：数据库写入失败");
  });

  test("启停失败期间新建了别的路由组，开关仍回到原位", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS, SERVER_ERROR);
    const toggling = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    await saveGroup(null, { ...CHEAP_GROUP, alias: "opus-fast" });
    await toggling;

    expect(aliases()).toEqual(["sonnet-cheap", "opus-fast"]);
    expect(allGroups()[0].enabled).toBe(true);
    expect(currentNotice()).toBe("停用路由组失败：数据库写入失败");
  });

  test("启停的 PUT 在途时删掉路由组，晚到的响应不把它加回", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS);
    const toggling = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    await deleteGroup(1);
    await toggling;

    expect(allGroups()).toEqual([]);
  });

  test("启停的 PUT 在途时保存了编辑，晚到的响应不回退编辑", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS);
    const toggling = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    await saveGroup(1, { ...CHEAP_GROUP, max_discount_ratio: 0.8 });
    await toggling;

    expect(backend.groups[0].max_discount_ratio).toBe(0.8);
    expect(allGroups()[0].max_discount_ratio).toBe(0.8);
  });

  test("别处删掉的路由组不被晚到的启停响应加回列表", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS);
    const toggling = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    backend.groups = [];
    await loadGroups();
    expect(allGroups()).toEqual([]);

    await toggling;
    expect(allGroups()).toEqual([]);
  });

  test("启停取最新记录和回滚都不再多发请求：开关回到服务器确认的位置", async () => {
    await signIn();
    const before = backend.callsTo("GET", "/groups").length;
    backend.delayNext("GET", "/groups", 0, SERVER_ERROR);
    backend.delayNext("GET", "/groups", 0, SERVER_ERROR);
    await setGroupEnabled(1, false);

    expect(allGroups()[0].enabled).toBe(true);
    expect(currentNotice()?.startsWith("停用路由组失败：")).toBe(true);
    expect(backend.callsTo("GET", "/groups")).toHaveLength(before + 1);
  });

  test("连续两次启停都失败时，开关回到服务器确认的位置", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS, SERVER_ERROR);
    const first = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    backend.delayNext("GET", "/groups", 0, SERVER_ERROR);
    const second = setGroupEnabled(1, true);
    await Promise.all([first, second]);

    expect(backend.groups[0].enabled).toBe(true);
    expect(allGroups()[0].enabled).toBe(true);
    expect(currentNotice()).toBe("启用路由组失败：数据库写入失败");
  });

  test("保存的 PUT 在途时启停了开关，晚到的保存结果不拨回开关", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS);
    const saving = saveGroup(1, { ...CHEAP_GROUP, enabled: true });
    await untilCalled("PUT", "/groups/1");
    await setGroupEnabled(1, false);
    expect(allGroups()[0].enabled).toBe(false);

    expect((await saving)?.enabled).toBe(true);
    expect(backend.groups[0].enabled).toBe(false);
    expect(allGroups()[0].enabled).toBe(false);
  });

  test("拉黑在途时启停了开关，晚到的拉黑结果不拨回开关", async () => {
    await signIn();
    backend.delayNext("POST", "/groups/1/block-provider", SLOW_MS);
    const blocking = blockProvider(1, "deepinfra/fp8");
    await untilCalled("POST", "/groups/1/block-provider");
    await setGroupEnabled(1, false);
    await blocking;

    expect(backend.groups[0].enabled).toBe(false);
    expect(allGroups()[0].enabled).toBe(false);
  });

  test("删除在途时启停失败，不出启停失败横幅", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS, SERVER_ERROR);
    backend.delayNext("DELETE", "/groups/1", SLOW_MS * 2);
    const toggling = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    const deleting = deleteGroup(1);
    await toggling;
    expect(currentNotice()).toBeNull();

    await deleting;
    expect(allGroups()).toEqual([]);
    expect(currentNotice()).toBeNull();
  });

  test("拉黑在途时删掉路由组，晚到的拉黑失败不出横幅", async () => {
    await signIn();
    backend.delayNext("POST", "/groups/1/block-provider", SLOW_MS, SERVER_ERROR);
    const blocking = blockProvider(1, "deepinfra/fp8");
    await untilCalled("POST", "/groups/1/block-provider");
    await deleteGroup(1);
    await blocking;

    expect(allGroups()).toEqual([]);
    expect(currentNotice()).toBeNull();
  });

  test("拉黑在途时启停失败，晚到的拉黑失败不覆盖启停失败横幅", async () => {
    await signIn();
    backend.delayNext("POST", "/groups/1/block-provider", SLOW_MS, { status: 500, body: { error: { message: "上游超时" } } });
    const blocking = blockProvider(1, "deepinfra/fp8");
    await untilCalled("POST", "/groups/1/block-provider");
    backend.delayNext("GET", "/groups", 0, SERVER_ERROR);
    await setGroupEnabled(1, false);
    await blocking;

    expect(allGroups()[0].enabled).toBe(true);
    expect(currentNotice()).toBe("停用路由组失败：数据库写入失败");
  });

  test("先发的删除晚于后发的删除失败，不出横幅", async () => {
    await signIn();
    backend.delayNext("DELETE", "/groups/1", SLOW_MS, SERVER_ERROR);
    const first = deleteGroup(1);
    await untilCalled("DELETE", "/groups/1");
    await deleteGroup(1);
    expect(allGroups()).toEqual([]);
    await first;

    expect(allGroups()).toEqual([]);
    expect(currentNotice()).toBeNull();
  });

  test("启停在途时删除失败，开关回到服务器确认的位置，横幅报删除失败", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS, SERVER_ERROR);
    const toggling = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    backend.delayNext("DELETE", "/groups/1", 0, SERVER_ERROR);
    await deleteGroup(1);
    expect(allGroups()[0].enabled).toBe(true);
    await toggling;

    expect(allGroups()[0].enabled).toBe(true);
    expect(currentNotice()).toBe("删除路由组失败：数据库写入失败");
  });

  test("启停取最新记录期间拉黑失败，开关回到服务器确认的位置", async () => {
    await signIn();
    backend.delayNext("GET", "/groups", SLOW_MS);
    const toggling = setGroupEnabled(1, false);
    backend.delayNext("POST", "/groups/1/block-provider", 0, SERVER_ERROR);
    await blockProvider(1, "deepinfra/fp8");
    expect(allGroups()[0].enabled).toBe(true);
    expect(currentNotice()).toBe("拉黑供应商失败：数据库写入失败");
    await toggling;

    expect(allGroups()[0].enabled).toBe(true);
    expect(backend.groups[0].enabled).toBe(true);
  });

  test("启停取最新记录期间保存编辑失败，开关回到服务器确认的位置，错误抛给表单", async () => {
    await signIn();
    backend.delayNext("GET", "/groups", SLOW_MS);
    const toggling = setGroupEnabled(1, false);
    backend.delayNext("PUT", "/groups/1", 0, SERVER_ERROR);
    let thrown: unknown = null;
    try {
      await saveGroup(1, { ...CHEAP_GROUP, max_discount_ratio: 0.8 });
    } catch (error) {
      thrown = error;
    }
    expect(thrown instanceof Error ? thrown.message : thrown).toBe("数据库写入失败");
    expect(allGroups()[0].enabled).toBe(true);
    await toggling;

    expect(allGroups()[0].enabled).toBe(true);
    expect(backend.groups[0].enabled).toBe(true);
  });

  test("后发的启停先失败、先发的启停晚到成功时，开关停在服务器落库的位置", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS);
    const first = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    backend.delayNext("GET", "/groups", 0, SERVER_ERROR);
    await setGroupEnabled(1, true);
    expect(allGroups()[0].enabled).toBe(true);
    await first;

    expect(backend.groups[0].enabled).toBe(false);
    expect(allGroups()[0].enabled).toBe(false);
  });

  test("先发的启停先成功、后发的启停晚到失败时，开关回到先发那次落库的位置", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS);
    const first = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    backend.delayNext("GET", "/groups", SLOW_MS * 2, SERVER_ERROR);
    const second = setGroupEnabled(1, true);
    await first;
    expect(allGroups()[0].enabled).toBe(true);
    await second;

    expect(backend.groups[0].enabled).toBe(false);
    expect(allGroups()[0].enabled).toBe(false);
  });

  test("更早的成功响应晚到，不覆盖更晚一次成功确认的位置", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS * 2);
    const first = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    backend.delayNext("PUT", "/groups/1", SLOW_MS / 10);
    await setGroupEnabled(1, true);
    await first;
    expect(allGroups()[0].enabled).toBe(true);

    backend.delayNext("GET", "/groups", 0, SERVER_ERROR);
    await setGroupEnabled(1, false);
    expect(backend.groups[0].enabled).toBe(true);
    expect(allGroups()[0].enabled).toBe(true);
  });

  test("别处停用后本地启用失败，开关回到最新记录的位置", async () => {
    await signIn();
    backend.groups[0] = { ...backend.groups[0], enabled: false };
    backend.delayNext("PUT", "/groups/1", 0, SERVER_ERROR);
    await setGroupEnabled(1, true);

    expect(allGroups()[0].enabled).toBe(false);
    expect(currentNotice()).toBe("启用路由组失败：数据库写入失败");
  });

  test("新建的路由组启停失败，开关回到创建时的位置", async () => {
    await signIn();
    const created = await saveGroup(null, { ...CHEAP_GROUP, alias: "haiku-night", enabled: false });
    backend.delayNext("GET", "/groups", 0, SERVER_ERROR);
    await setGroupEnabled(created!.id, true);

    expect(allGroups().find((group) => group.id === created!.id)?.enabled).toBe(false);
  });

  test("启停在途时删除回 deleted: false，开关回到服务器确认的位置", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS, SERVER_ERROR);
    const toggling = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    backend.delayNext("DELETE", "/groups/1", 0, { status: 200, body: { deleted: false } });
    await deleteGroup(1);
    expect(allGroups()[0].enabled).toBe(true);
    await toggling;

    expect(aliases()).toEqual(["sonnet-cheap"]);
    expect(allGroups()[0].enabled).toBe(true);
  });

  test("停用成功后再启用失败，开关回到停用后的位置", async () => {
    await signIn();
    await setGroupEnabled(1, false);
    backend.delayNext("GET", "/groups", 0, SERVER_ERROR);
    await setGroupEnabled(1, true);

    expect(backend.groups[0].enabled).toBe(false);
    expect(allGroups()[0].enabled).toBe(false);
  });

  test("启停在途时拉黑供应商，被取代的启停失败不出横幅", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS, SERVER_ERROR);
    const toggling = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    await blockProvider(1, "deepinfra/fp8");
    await toggling;

    expect(allGroups()[0].blocked_providers).toContain("deepinfra/fp8");
    expect(allGroups()[0].enabled).toBe(true);
    expect(currentNotice()).toBeNull();
  });

  test("后发启停读到的旧记录晚于先发启停的成功确认到达时，不把确认改回旧值", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS);
    const first = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    backend.delayNext("GET", "/groups", SLOW_MS * 2, staleGroups());
    backend.delayNext("PUT", "/groups/1", 0, SERVER_ERROR);
    await Promise.all([first, setGroupEnabled(1, true)]);

    expect(backend.groups[0].enabled).toBe(false);
    expect(allGroups()[0].enabled).toBe(false);
    expect(currentNotice()).toBe("启用路由组失败：数据库写入失败");
  });

  test("被取代的启停晚到成功时，更早发起的载入返回的旧列表不写回", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS);
    const first = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    backend.delayNext("GET", "/groups", 0, SERVER_ERROR);
    await setGroupEnabled(1, true);
    expect(allGroups()[0].enabled).toBe(true);
    const revision = groupRevision(1);
    backend.delayNext("GET", "/groups", SLOW_MS * 2, staleGroups());
    const pending = loadGroups();
    await first;
    expect(allGroups()[0].enabled).toBe(false);
    expect(groupRevision(1)).toBeGreaterThan(revision);
    await pending;

    expect(backend.groups[0].enabled).toBe(false);
    expect(allGroups()[0].enabled).toBe(false);
  });

  test("被取代的启停成功时后发修改仍在途，之后返回的旧列表不写回", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS);
    const toggling = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    backend.delayNext("POST", "/groups/1/block-provider", SLOW_MS * 2, SERVER_ERROR);
    const blocking = blockProvider(1, "deepinfra/fp8");
    await untilCalled("POST", "/groups/1/block-provider");
    backend.delayNext("GET", "/groups", SLOW_MS * 3, staleGroups());
    await Promise.all([toggling, blocking, loadGroups()]);

    expect(backend.groups[0].enabled).toBe(false);
    expect(allGroups()[0].enabled).toBe(false);
  });

  test("启停在途时载入的旧列表先返回，开关不闪回旧位置", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS * 2);
    const toggling = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    backend.delayNext("GET", "/groups", 0, staleGroups());
    await loadGroups();
    expect(allGroups()[0].enabled).toBe(false);
    await toggling;

    expect(allGroups()[0].enabled).toBe(false);
  });

  test("启停在途时载入的列表先返回，不吞掉先发启停晚到的成功确认", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS * 2);
    const first = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    const gets = backend.callsTo("GET", "/groups").length;
    backend.delayNext("GET", "/groups", SLOW_MS * 3, SERVER_ERROR);
    const second = setGroupEnabled(1, true);
    await untilCalled("GET", "/groups", gets + 1);
    backend.delayNext("GET", "/groups", 0, staleGroups());
    await loadGroups();
    await Promise.all([first, second]);

    expect(backend.groups[0].enabled).toBe(false);
    expect(allGroups()[0].enabled).toBe(false);
  });

  test("保存失败晚到时启停仍在取最新记录，不把新拨的开关拨回", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS, SERVER_ERROR);
    const saving = saveGroup(1, { ...CHEAP_GROUP, max_discount_ratio: 0.8 }).catch((error: unknown) => (error instanceof Error ? error.message : error));
    await untilCalled("PUT", "/groups/1");
    backend.delayNext("GET", "/groups", SLOW_MS * 3);
    const toggling = setGroupEnabled(1, false);
    expect(await saving).toBe("数据库写入失败");
    expect(allGroups()[0].enabled).toBe(false);
    await toggling;

    expect(backend.groups[0].enabled).toBe(false);
    expect(allGroups()[0].enabled).toBe(false);
  });

  test("被拉黑取代的保存先成功时，拉黑结束前开关不翻，拉黑失败后回到保存落库的位置", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS);
    backend.delayNext("POST", "/groups/1/block-provider", SLOW_MS * 2, SERVER_ERROR);
    const saving = saveGroup(1, { ...CHEAP_GROUP, enabled: false });
    await untilCalled("PUT", "/groups/1");
    const blocking = blockProvider(1, "deepinfra/fp8");
    await saving;
    expect(allGroups()[0].enabled).toBe(true);
    await blocking;

    expect(backend.groups[0].enabled).toBe(false);
    expect(allGroups()[0].enabled).toBe(false);
  });

  test("被下一次保存取代的保存先成功时，下一次结束前开关不翻，下一次失败后回到先前落库的位置", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS);
    backend.delayNext("PUT", "/groups/1", SLOW_MS * 2, SERVER_ERROR);
    const first = saveGroup(1, { ...CHEAP_GROUP, enabled: false });
    await untilCalled("PUT", "/groups/1");
    const second = saveGroup(1, { ...CHEAP_GROUP, max_discount_ratio: 0.8 }).catch((error: unknown) => (error instanceof Error ? error.message : error));
    await first;
    expect(allGroups()[0].enabled).toBe(true);
    expect(await second).toBe("数据库写入失败");

    expect(backend.groups[0].enabled).toBe(false);
    expect(allGroups()[0].enabled).toBe(false);
  });

  test("被删除取代的保存先成功时，删除结束前开关不翻，删除失败后回到保存落库的位置", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS);
    backend.delayNext("DELETE", "/groups/1", SLOW_MS * 2, SERVER_ERROR);
    const saving = saveGroup(1, { ...CHEAP_GROUP, enabled: false });
    await untilCalled("PUT", "/groups/1");
    const deleting = deleteGroup(1);
    await saving;
    expect(allGroups()[0].enabled).toBe(true);
    await deleting;

    expect(backend.groups[0].enabled).toBe(false);
    expect(allGroups()[0].enabled).toBe(false);
    expect(currentNotice()).toBe("删除路由组失败：数据库写入失败");
  });

  test("两次被取代的启停成功倒序到达，最后一次失败时回到较晚那次确认的位置", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS * 3);
    const first = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    backend.delayNext("PUT", "/groups/1", SLOW_MS);
    const second = setGroupEnabled(1, true);
    await untilCalled("PUT", "/groups/1", 2);
    backend.delayNext("GET", "/groups", SLOW_MS * 5, SERVER_ERROR);
    await Promise.all([first, second, setGroupEnabled(1, false)]);

    expect(backend.groups[0].enabled).toBe(true);
    expect(allGroups()[0].enabled).toBe(true);
    expect(currentNotice()).toBe("停用路由组失败：数据库写入失败");
  });

  test("后发启停先失败、载入的旧列表又先于先发启停返回时，先发启停晚到的成功确认仍生效", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS);
    const first = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    backend.delayNext("GET", "/groups", 0, SERVER_ERROR);
    await setGroupEnabled(1, true);
    expect(allGroups()[0].enabled).toBe(true);
    backend.delayNext("GET", "/groups", 0, staleGroups());
    await loadGroups();
    expect(allGroups()[0].enabled).toBe(true);
    await first;

    expect(backend.groups[0].enabled).toBe(false);
    expect(allGroups()[0].enabled).toBe(false);
  });

  test("启停在途时拉黑先失败、载入的旧列表再返回，先发启停晚到的成功确认仍生效", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS * 3);
    const toggling = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    backend.delayNext("POST", "/groups/1/block-provider", SLOW_MS, SERVER_ERROR);
    const blocking = blockProvider(1, "deepinfra/fp8");
    await untilCalled("POST", "/groups/1/block-provider");
    backend.delayNext("GET", "/groups", SLOW_MS * 2, staleGroups());
    await Promise.all([toggling, blocking, loadGroups()]);

    expect(backend.groups[0].enabled).toBe(false);
    expect(allGroups()[0].enabled).toBe(false);
  });

  test("更早的启停仍在途时载入的列表不把已确认的位置退回更早的序号", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS * 3);
    const first = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    backend.delayNext("PUT", "/groups/1", SLOW_MS / 10);
    await setGroupEnabled(1, true);
    backend.delayNext("GET", "/groups", 0, SERVER_ERROR);
    await setGroupEnabled(1, false);
    expect(allGroups()[0].enabled).toBe(true);
    await loadGroups();
    await first;
    expect(allGroups()[0].enabled).toBe(true);

    backend.delayNext("GET", "/groups", 0, SERVER_ERROR);
    await setGroupEnabled(1, false);
    expect(backend.groups[0].enabled).toBe(true);
    expect(allGroups()[0].enabled).toBe(true);
  });

  test("被取代的启停仍在途时载入到服务器的新状态，之后的启停失败回到载入确认的位置", async () => {
    await signIn();
    const gets = backend.callsTo("GET", "/groups").length;
    backend.delayNext("GET", "/groups", SLOW_MS, SERVER_ERROR);
    const first = setGroupEnabled(1, false);
    await untilCalled("GET", "/groups", gets + 1);
    await setGroupEnabled(1, true);
    backend.groups[0] = { ...backend.groups[0], enabled: false };
    await loadGroups();
    expect(allGroups()[0].enabled).toBe(false);
    await first;
    backend.delayNext("GET", "/groups", 0, SERVER_ERROR);
    await setGroupEnabled(1, true);

    expect(allGroups()[0].enabled).toBe(false);
  });

  test("两个修改在途、第三个已失败时载入的旧列表，不吞掉最早那次启停晚到的成功确认", async () => {
    await signIn();
    backend.delayNext("PUT", "/groups/1", SLOW_MS * 2);
    const toggling = setGroupEnabled(1, false);
    await untilCalled("PUT", "/groups/1");
    backend.delayNext("POST", "/groups/1/block-provider", SLOW_MS * 3, SERVER_ERROR);
    const blocking = blockProvider(1, "deepinfra/fp8");
    await untilCalled("POST", "/groups/1/block-provider");
    backend.delayNext("POST", "/groups/1/block-provider", 0, SERVER_ERROR);
    await blockProvider(1, "deepinfra/fp8");
    backend.delayNext("GET", "/groups", 0, staleGroups());
    await loadGroups();
    await Promise.all([toggling, blocking]);

    expect(backend.groups[0].enabled).toBe(false);
    expect(allGroups()[0].enabled).toBe(false);
  });

  test("被取代的拉黑晚到成功时后发启停仍在途，开关不提前拨回", async () => {
    await signIn();
    backend.delayNext("POST", "/groups/1/block-provider", SLOW_MS);
    const blocking = blockProvider(1, "deepinfra/fp8");
    await untilCalled("POST", "/groups/1/block-provider");
    backend.delayNext("GET", "/groups", SLOW_MS * 3);
    const toggling = setGroupEnabled(1, false);
    await blocking;
    expect(allGroups()[0].enabled).toBe(false);
    await toggling;

    expect(backend.groups[0].enabled).toBe(false);
    expect(allGroups()[0].enabled).toBe(false);
  });

  test("登录后首次载入路由组途中拉黑供应商，列表重新载入而不留空", async () => {
    backend.delayNext("GET", "/groups", SLOW_MS);
    const signingIn = login(PASSWORD, API);
    await untilCalled("GET", "/groups");
    await blockProvider(1, "deepinfra/fp8");
    expect(allGroups()).toEqual([]);
    await signingIn;

    expect(aliases()).toEqual(["sonnet-cheap"]);
    expect(allGroups()[0].blocked_providers).toContain("deepinfra/fp8");
    expect(backend.callsTo("GET", "/groups")).toHaveLength(2);
  });
});
