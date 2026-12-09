import { type App, expect, open, test } from "nsh/test";
import type { GroupPayload } from "./src/api/types";
import { type FakeBackend, PASSWORD } from "./testing/fakeBackend";
import {
  CHEAP_GROUP,
  CLIENT_START,
  KEY_DEEPINFRA,
  KEY_NOVITA,
  KEY_SONNET,
  SECONDS_TO_NEXT_POLL,
  seededBackend,
} from "./testing/fixtures";

const PRIMARY = "#d95f2bff";
const UTC_PLUS_8 = "role:option[/^UTC\\+08:00/]";

function openConsole(backend: FakeBackend): Promise<App> {
  return open("./App.tsx", {
    platform: "web",
    width: 1600,
    height: 1000,
    clock: { time: CLIENT_START },
    network: backend.routes,
  });
}

async function signIn(app: App) {
  await typePasswordAndLogIn(app);
  await app.waitFor("id:pool-1");
}

async function typePasswordAndLogIn(app: App) {
  await app.type("label:管理密码", PASSWORD);
  await app.press("role:button[登录]");
}

async function openSection(app: App, tab: string, pageId: string) {
  await app.press(`role:tab[${tab}]`);
  await app.waitFor(`id:${pageId}`);
}

/** 服务器和浏览器的时钟一起走 `seconds` 秒，一次一秒。 */
async function advance(app: App, backend: FakeBackend, seconds: number) {
  for (let second = 0; second < seconds; second += 1) {
    backend.nowMs += 1000;
    await app.clock!.runFor(1000);
  }
}

/** 屏幕上紧跟在 `label` 后面的那段文字。 */
function textAfter(app: App, label: string): string {
  const texts = app.texts();
  const at = texts.indexOf(label);
  if (at < 0) throw new Error(`屏幕上没有“${label}”`);
  return texts[at + 1];
}

const secondsIn = (text: string) => {
  const match = /(?:(\d+)m )?(\d+)s/.exec(text);
  if (!match) throw new Error(`不是倒计时：${text}`);
  return Number(match[1] ?? 0) * 60 + Number(match[2]);
};

async function retype(app: App, selector: string, text: string) {
  await app.clear(selector);
  await app.type(selector, text);
}

async function choose(app: App, select: string, option: string) {
  await app.press(`label:${select}`);
  await app.press(option);
  await app.waitFor(option, { state: "gone" });
}

test("密码错误时停在锁屏并说明原因，空密码不发请求", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  expect(app.value("label:管理 API 地址")).toBe("http://127.0.0.1:8090/admin/api");

  await app.press("role:button[登录]");
  await app.waitFor("输入管理密码（环境变量 ADMIN_PASSWORD 的值）。");
  expect(backend.calls).toEqual([]);

  await app.type("label:管理密码", "not-the-password");
  await app.press("role:button[登录]");
  await app.waitFor("管理密码不正确。");
  expect(app.requests().map((request) => [request.method, request.url, request.headers.authorization])).toEqual([
    ["GET", "http://127.0.0.1:8090/admin/api/settings", "Bearer not-the-password"],
  ]);
  expect(app.shows("id:dashboard-page")).toBe(false);
});

test("登录用 Bearer 密码请求 /settings，登录框里填的 API 地址生效", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await retype(app, "label:管理 API 地址", "http://127.0.0.1:8090/admin/api/");
  await signIn(app);

  expect(app.requests()[0]).toMatchObject({
    method: "GET",
    url: "http://127.0.0.1:8090/admin/api/settings",
    headers: { authorization: `Bearer ${PASSWORD}` },
  });
  expect(backend.calls.map((call) => `${call.method} ${call.path}`).sort()).toEqual(
    ["GET /settings", "GET /groups", "GET /pools/live", "GET /logs"].sort(),
  );
});

test("看板显示第 1 顺位折数、按服务器时钟走的倒计时和汇总", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);

  expect(textAfter(app, "下次轮询")).toBe(`${SECONDS_TO_NEXT_POLL}s`);
  expect(textAfter(app, "快照编译于")).toMatch(/^\d{2}:\d{2}:\d{2}$/);
  expect(textAfter(app, "活跃路由组")).toBe("1");
  expect(textAfter(app, "入池候选")).toBe("3");
  expect(textAfter(app, "冷却中节点")).toBe("1");

  const ladder = app.texts().slice(app.texts().indexOf("#1"), app.texts().indexOf("未入池节点（1）"));
  expect(ladder).toEqual([
    "#1", "2.8 折 / 0.28x", "deepseek/deepseek-chat", "T1", "DeepInfra", "fp8", "deepinfra/fp8",
    "$0.2954 / $1.1605", "1h 02m", "820 ms", "61.5 TPS", "可用", "拉黑",
    "#2", "4.75 折 / 0.475x", "anthropic/claude-sonnet-4", "T2", "Amazon Bedrock", "unknown", "bedrock",
    "$1.4243 / $7.1213", "常驻", "—", "—", "冷门试探", "拉黑",
    "—", "3.2 折 / 0.32x", "deepseek/deepseek-chat", "T1", "Novita", "fp8", "novita",
    "$0.3376 / $1.3293", "常驻", "820 ms", "61.5 TPS", "冷却 1m 15s", "ttft_timeout", "拉黑", "解除冷却",
  ]);
  expect(app.spanStyle("text:2.8 折 / 0.28x").color).toBe(PRIMARY);
  expect(app.spanStyle("text:#1").color).toBe(PRIMARY);
  expect(app.spanStyle("text:4.75 折 / 0.475x").color).not.toBe(PRIMARY);
  expect(app.texts().slice(app.texts().indexOf("sonnet-cheap"), app.texts().indexOf("#"))).toEqual([
    "sonnet-cheap", "messages", "blended", "已启用", "时间窗生效",
  ]);

  await advance(app, backend, 3);
  const poll = secondsIn(textAfter(app, "下次轮询"));
  expect(poll).toBeLessThan(SECONDS_TO_NEXT_POLL);
  expect(poll).toBeGreaterThanOrEqual(SECONDS_TO_NEXT_POLL - 4);
  const cooling = secondsIn(app.texts().find((text) => text.startsWith("冷却 "))!);
  expect(cooling).toBeLessThan(75);
  expect(cooling).toBeGreaterThanOrEqual(71);

  await advance(app, backend, 30);
  const later = secondsIn(textAfter(app, "下次轮询"));
  expect(later).toBeLessThanOrEqual(SECONDS_TO_NEXT_POLL - 32);
  expect(later).toBeGreaterThanOrEqual(SECONDS_TO_NEXT_POLL - 34);
});

test("告警、停用和时间窗外的路由组在卡片上标出", async () => {
  const backend = seededBackend();
  backend.addGroup(
    { ...CHEAP_GROUP, alias: "opus-broken", enabled: false, protocol: "both", price_mode: "strict" },
    {
      scheduleActive: false,
      configError: "配置不合法: 候选模型列表不能为空",
      fetchErrors: [{ model_id: "anthropic/claude-opus-4", error: "HTTP 502" }],
    },
  );
  const app = await openConsole(backend);
  await signIn(app);
  await app.waitFor("id:pool-2");

  const card = app.texts().slice(app.texts().indexOf("opus-broken"));
  expect(card.slice(0, 9)).toEqual([
    "opus-broken", "both", "strict", "已停用", "时间窗外",
    "配置不合法，这个路由组没有候选：配置不合法: 候选模型列表不能为空",
    "拉取 anthropic/claude-opus-4 的端点失败，沿用上一轮的结果：HTTP 502",
    "没有入池的端点", "这个路由组的请求会直接返回 503。展开下面的未入池节点查看原因。",
  ]);
  expect(textAfter(app, "活跃路由组")).toBe("1");
});

test("未入池节点明细展开后列出淘汰原因，再点收起", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);

  expect(app.shows("above_red_line")).toBe(false);
  await app.press("role:button[未入池节点（1）]");
  await app.waitFor("above_red_line");
  const rejected = app.texts().slice(app.texts().indexOf("淘汰原因") + 2, app.texts().indexOf("请求流水"));
  expect(rejected).toEqual([
    "anthropic/claude-sonnet-4", "T2", "Anthropic", "anthropic", "unknown",
    "above_red_line", "含费加权成本 28.485，红线 13.5",
  ]);
  await app.press("role:button[未入池节点（1）]");
  await app.waitFor("above_red_line", { state: "gone" });
});

test("解除冷却按冷却键发 DELETE，节点回到阶梯", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);

  await app.press(`label:解除冷却 ${KEY_NOVITA}`);
  await app.waitFor("role:button[解除冷却]", { state: "gone" });
  expect(backend.calls.filter((call) => call.method === "DELETE").map((call) => call.path)).toEqual([
    `/cooldowns?key=${encodeURIComponent(KEY_NOVITA)}`,
  ]);
  expect(encodeURIComponent(KEY_NOVITA)).toBe("deepseek%2Fdeepseek-chat%7Cnovita%7Cfp8");
  expect(backend.cooldowns.size).toBe(0);
  expect(textAfter(app, "冷却中节点")).toBe("0");
  expect(app.texts()).toContain("#3");
  expect(app.texts().some((text) => text.startsWith("冷却 "))).toBe(false);
});

test("一键拉黑把 provider_tag 发给 block-provider，看板和路由组列表都跟着变", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);

  await app.press("label:拉黑 deepinfra/fp8");
  await app.waitFor("未入池节点（2）");
  expect(backend.callsTo("POST", "/groups/1/block-provider").map((call) => call.body)).toEqual([
    { provider: "deepinfra/fp8" },
  ]);
  expect(app.shows(`id:entry-1-${KEY_DEEPINFRA}`)).toBe(false);
  expect(app.shows(`id:entry-1-${KEY_SONNET}`)).toBe(true);
  expect(app.spanStyle("text:4.75 折 / 0.475x").color).toBe(PRIMARY);
  expect(textAfter(app, "入池候选")).toBe("2");

  await openSection(app, "路由组规则", "groups-page");
  await app.press("label:编辑 sonnet-cheap");
  await app.waitFor("label:移出黑名单 deepinfra/fp8");
  expect(app.shows("label:移出黑名单 sketchy-gpu")).toBe(true);
});

test("强制刷新调用 /refresh 并重新载入看板和流水", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);
  await advance(app, backend, 3);
  const compiledBefore = textAfter(app, "快照编译于");
  const dashboardLoads = () => backend.callsTo("GET", "/pools/live").length;
  const loadsBefore = dashboardLoads();
  backend.logs = [{ ...backend.logs[0], request_id: "req-4", outcome: "all_candidates_failed", status_code: 503 }, ...backend.logs];

  await app.press("role:button[强制刷新]");
  await app.waitFor("503 all_candidates_failed");
  expect(backend.callsTo("POST", "/refresh")).toHaveLength(1);
  expect(backend.refreshCount).toBe(1);
  expect(dashboardLoads()).toBe(loadsBefore + 1);
  expect(textAfter(app, "下次轮询")).toBe("1m 00s");
  expect(textAfter(app, "快照编译于")).not.toBe(compiledBefore);
});

test("请求流水显示结果、成交折数和升舱跳数，可以按结果和路由组筛选", async () => {
  const backend = seededBackend();
  backend.logs = [{ ...backend.logs[2], request_id: "req-9", group_alias: "haiku-night" }, ...backend.logs];
  const app = await openConsole(backend);
  await signIn(app);

  const rows = () => {
    const texts = app.texts();
    return texts.slice(texts.indexOf("Tokens 入 / 出") + 1);
  };
  expect(textAfter(app, "请求流水")).toBe("4 / 4 条，保留最近 200 条");
  expect(rows().slice(11, 33).map((text) => text.replace(/^\d{2}:\d{2}:\d{2}$/, "<时间>"))).toEqual([
    "<时间>", "sonnet-cheap", "200 success", "anthropic/claude-sonnet-4", "bedrock", "unknown",
    "4.75 折", "Hop 2", "2890 ms", "5210 ms", "1820 / 412",
    "<时间>", "sonnet-cheap", "503 empty_pool", "路由组不在生效时间窗内", "—", "—", "—", "—", "—", "1 ms", "0 / 0",
  ]);
  expect(app.count("text:Hop 0")).toBe(2);
  expect(app.spanStyle("text:Hop 2").color).toBe(PRIMARY);
  expect(app.spanStyle("text:Hop 0 >> nth=0").color).not.toBe(PRIMARY);

  await choose(app, "按结果筛选", "role:option[empty_pool]");
  expect(textAfter(app, "请求流水")).toBe("1 / 4 条，保留最近 200 条");
  expect(rows().slice(1, 3)).toEqual(["sonnet-cheap", "503 empty_pool"]);
  expect(app.shows("text:Hop 2")).toBe(false);

  await choose(app, "按结果筛选", "role:option[全部结果]");
  await choose(app, "按路由组筛选", "role:option[haiku-night]");
  expect(textAfter(app, "请求流水")).toBe("1 / 4 条，保留最近 200 条");
  expect(rows().slice(1, 3)).toEqual(["haiku-night", "200 success"]);

  await choose(app, "按结果筛选", "role:option[empty_pool]");
  expect(app.texts()).toContain("没有符合筛选条件的请求");
});

test("列表上的启停开关先取最新记录，再带齐全部字段 PUT", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);
  await openSection(app, "路由组规则", "groups-page");
  backend.groups[0] = { ...backend.groups[0], blocked_providers: ["sketchy-gpu", "added-elsewhere"] };

  await app.press("label:启用 sonnet-cheap");
  await app.waitUntil(() => backend.callsTo("PUT", "/groups/1").length === 1);
  const expected: GroupPayload = { ...CHEAP_GROUP, enabled: false, blocked_providers: ["sketchy-gpu", "added-elsewhere"] };
  expect(backend.callsTo("PUT", "/groups/1")[0].body).toEqual(expected);
  expect(backend.groups[0]).toMatchObject(expected);

  await app.press("label:启用 sonnet-cheap");
  await app.waitUntil(() => backend.callsTo("PUT", "/groups/1").length === 2);
  expect(backend.callsTo("PUT", "/groups/1")[1].body).toEqual({ ...expected, enabled: true });
});

test("编辑路由组：红线价格随输入更新，保存的 PUT 请求体不丢字段", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);
  await openSection(app, "路由组规则", "groups-page");
  await app.press("label:编辑 sonnet-cheap");
  await app.waitFor("编辑路由组 sonnet-cheap");

  expect(app.texts()).toContain("入 $1.50 / 出 $7.50 $/1M");
  expect(app.texts()).toContain("OpenRouter 裸价上限（再除以手续费乘数 1.055）");
  expect(app.texts()).toContain("入 $1.4218 / 出 $7.109 $/1M");

  await retype(app, "label:输入基准价 baseline_prompt_1m", "4");
  expect(app.texts()).toContain("入 $2.00 / 出 $7.50 $/1M");
  expect(app.texts()).toContain("入 $1.8957 / 出 $7.109 $/1M");
  await retype(app, "label:最高折扣红线 max_discount_ratio", "0.25");
  expect(app.texts()).toContain("入 $1.00 / 出 $3.75 $/1M");
  expect(app.texts()).toContain("入 $0.9479 / 出 $3.5545 $/1M");
  await app.press("role:button[7 折]");
  expect(app.value("label:最高折扣红线 max_discount_ratio")).toBe("0.7");
  expect(app.texts()).toContain("入 $2.80 / 出 $10.50 $/1M");
  expect(app.texts()).toContain("入 $2.654 / 出 $9.9526 $/1M");
  await retype(app, "label:最高折扣红线 max_discount_ratio", "1.5");
  expect(app.texts()).toContain("填好基准价和折扣红线后，这里显示折后的价格上限。");
  await app.press("role:button[7 折]");

  await app.press("label:允许 fp16");
  await app.press("label:工具调用 fp8");
  await app.press("label:工具调用 bf16");
  await choose(app, "绑定协议", "role:option[/^both/]");
  await choose(app, "计费模式", "role:option[/^strict/]");

  await choose(app, "填写用的时区", UTC_PLUS_8);
  expect(app.value("label:时间窗 1 开始")).toBe("06:00");
  expect(app.value("label:时间窗 1 结束")).toBe("10:00");
  expect(app.value("label:生效时刻 valid_from")).toBe("2026-12-01 08:00");
  expect(app.count("text:/^时间窗 \\d+（/")).toBe(1);
  await app.press("id:window-1 >> role:button[周二]");
  await retype(app, "label:时间窗 1 结束", "09:30");
  const preview = app.texts().slice(app.texts().indexOf("保存到 schedule.windows 的 UTC 子窗口") + 1, -2);
  expect(preview).toEqual(["UTC 周日、周一 22:00–24:00", "UTC 周一、周二 00:00–01:30"]);

  await app.press("role:button[保存路由组]");
  await app.waitFor("编辑路由组 sonnet-cheap", { state: "gone" });
  const puts = backend.callsTo("PUT", "/groups/1");
  expect(puts).toHaveLength(1);
  const expected: GroupPayload = {
    ...CHEAP_GROUP,
    protocol: "both",
    price_mode: "strict",
    baseline_prompt_1m: 4,
    max_discount_ratio: 0.7,
    filters: {
      ...CHEAP_GROUP.filters,
      allowed_quantizations: ["fp16", "fp8", "unknown"],
      tools_quantizations: ["bf16"],
    },
    schedule: {
      ...CHEAP_GROUP.schedule,
      windows: [
        { utc_days: ["sunday", "monday"], utc_start: 2200, utc_end: 2400 },
        { utc_days: ["monday", "tuesday"], utc_start: 0, utc_end: 130 },
      ],
    },
  };
  expect(puts[0].body).toEqual(expected);
  expect(Object.keys(puts[0].body as object).sort()).toEqual(Object.keys(CHEAP_GROUP).sort());
  expect(app.texts().slice(app.texts().indexOf("sonnet-cheap"), app.texts().indexOf("sonnet-cheap") + 5)).toEqual([
    "sonnet-cheap", "both", "strict", "7 折", "$4.00 / $15.00",
  ]);
});

test("点了编辑、在路由组返回前又点新建时，晚到的路由组不改新建抽屉", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);
  await openSection(app, "路由组规则", "groups-page");
  backend.delayNext("GET", "/groups", 2000);
  await app.press("label:编辑 sonnet-cheap");
  await app.press("role:button[新建路由组…]");
  await app.waitFor("text:新建路由组");

  await app.wait(3000);
  expect(backend.callsTo("GET", "/groups")).toHaveLength(2);
  expect(app.shows("text:新建路由组")).toBe(true);
  expect(app.shows("编辑路由组 sonnet-cheap")).toBe(false);
  expect(app.value("label:别名 alias")).toBe("");
});

test("点了编辑、在路由组返回前删掉这个路由组时，晚到的路由组不打开编辑抽屉", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);
  await openSection(app, "路由组规则", "groups-page");
  backend.delayNext("GET", "/groups", 2000);
  await app.press("label:编辑 sonnet-cheap");
  app.onDialog(() => "删除");
  await app.press("label:删除 sonnet-cheap");
  await app.waitFor("还没有路由组");

  await app.wait(3000);
  expect(backend.callsTo("GET", "/groups")).toHaveLength(2);
  expect(app.shows("编辑路由组 sonnet-cheap")).toBe(false);
  expect(app.shows("还没有路由组")).toBe(true);
});

test("保存在途时取消再新建，晚到的保存结果不关新建抽屉", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);
  await openSection(app, "路由组规则", "groups-page");
  await app.press("label:编辑 sonnet-cheap");
  await app.waitFor("编辑路由组 sonnet-cheap");
  backend.delayNext("PUT", "/groups/1", 2000);
  await app.press("role:button[保存路由组]");
  await app.press("role:button[取消]");
  await app.waitFor("编辑路由组 sonnet-cheap", { state: "gone" });
  await app.press("role:button[新建路由组…]");
  await app.waitFor("text:新建路由组");
  expect(app.enabled("role:button[保存路由组]")).toBe(true);

  await app.wait(3000);
  expect(backend.callsTo("PUT", "/groups/1")).toHaveLength(1);
  expect(app.shows("text:新建路由组")).toBe(true);
  expect(app.enabled("role:button[保存路由组]")).toBe(true);
});

test("保存在途时取消再新建，被取消的保存失败不报到新建抽屉，也不提前结束新建的保存", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);
  await openSection(app, "路由组规则", "groups-page");
  await app.press("label:编辑 sonnet-cheap");
  await app.waitFor("编辑路由组 sonnet-cheap");
  backend.delayNext("PUT", "/groups/1", 2000, { status: 500, body: { error: { code: "internal", message: "数据库写入失败" } } });
  await app.press("role:button[保存路由组]");
  await app.press("role:button[取消]");
  await app.waitFor("编辑路由组 sonnet-cheap", { state: "gone" });
  await app.press("role:button[新建路由组…]");
  await app.waitFor("text:新建路由组");
  await app.type("label:别名 alias", "haiku-night");
  await app.type("label:输入基准价 baseline_prompt_1m", "1");
  await app.type("label:输出基准价 baseline_completion_1m", "5");
  await app.type("label:模型 1", "deepseek/deepseek-chat");
  backend.delayNext("POST", "/groups", 6000);
  await app.press("role:button[保存路由组]");
  expect(app.enabled("role:button[保存路由组]")).toBe(false);

  await app.wait(3000);
  expect(backend.callsTo("PUT", "/groups/1")).toHaveLength(1);
  expect(backend.callsTo("POST", "/groups")).toHaveLength(1);
  expect(app.texts().some((text) => text.startsWith("保存失败"))).toBe(false);
  expect(app.shows("text:新建路由组")).toBe(true);
  expect(app.enabled("role:button[保存路由组]")).toBe(false);

  await app.waitFor("text:新建路由组", { state: "gone" });
  expect(backend.groups.map((group) => group.alias)).toEqual(["sonnet-cheap", "haiku-night"]);
});

test("新建路由组：填错不提交；UTC+8 的 06:00–10:00 拆成两个 UTC 子窗口 POST", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);
  await openSection(app, "路由组规则", "groups-page");
  await app.press("role:button[新建路由组…]");
  await app.waitFor("text:新建路由组");

  await app.press("role:button[保存路由组]");
  await app.waitFor("有字段没填对，改好标红的字段再保存。");
  expect(app.texts()).toContain("填一个别名，下游请求用它作 model。");
  expect(app.texts()).toContain("模型 ID 写成 author/slug，如 deepseek/deepseek-chat。");
  expect(backend.callsTo("POST", "/groups")).toEqual([]);

  await app.type("label:别名 alias", "sonnet-cheap");
  await choose(app, "绑定协议", "role:option[/^responses/]");
  await app.type("label:输入基准价 baseline_prompt_1m", "1");
  await app.type("label:输出基准价 baseline_completion_1m", "5");
  await app.press("role:button[3 折]");
  expect(app.texts()).toContain("入 $0.30 / 出 $1.50 $/1M");
  await retype(app, "label:首包超时 failover_ttft_ms", "1800");
  await retype(app, "label:冷却时长 cooldown_sec", "120");
  await app.type("label:模型 1", "deepseek/deepseek-chat");
  await app.press("role:button[添加模型]");
  await retype(app, "label:梯队 2", "2");
  await app.type("label:模型 2", "anthropic/claude-sonnet-4");
  await app.press("role:button[添加模型]");
  await app.type("label:模型 3", "typo/model");
  await app.press("label:删除模型 3");
  await app.press("label:允许 fp16");
  await app.press("label:允许 unknown");
  await app.press("label:工具调用 fp16");
  await app.type("label:最小上下文 min_context_length", "32000");
  await app.type("label:最低可用率 min_uptime", "99");
  await app.type("label:最高 p90 首字延迟 max_ttft_p90_ms", "3000");
  await app.type("label:最低 p90 吞吐 min_throughput_p90_tps", "25");
  await app.type("label:要拉黑的供应商", "Sketchy-GPU");
  await app.press("role:button[加入黑名单]");
  await app.type("label:要拉黑的供应商", "to-remove");
  await app.submit("label:要拉黑的供应商");
  await app.press("label:移出黑名单 to-remove");

  await choose(app, "填写用的时区", UTC_PLUS_8);
  await retype(app, "label:涨价缓冲 grace_buffer_sec", "20");
  await app.type("label:生效时刻 valid_from", "2026-12-08 08:00");
  expect(app.texts()).toContain("即 2026-12-08 00:00 UTC。");
  expect(app.texts()).toContain("没有时间窗：在起止时刻之内全天生效。");
  await app.press("role:button[添加时间窗]");
  expect(app.texts()).toContain("有时间窗没填对，改好之后显示换算结果。");
  await app.press("id:window-1 >> role:button[周一]");
  await retype(app, "label:时间窗 1 开始", "06:00");
  await retype(app, "label:时间窗 1 结束", "10:00");
  const preview = app.texts().slice(app.texts().indexOf("保存到 schedule.windows 的 UTC 子窗口") + 1, -2);
  expect(preview).toEqual(["UTC 周日 22:00–24:00", "UTC 周一 00:00–02:00"]);

  await app.press("role:button[保存路由组]");
  await app.waitFor("保存失败：alias sonnet-cheap 已被占用");
  expect(backend.groups).toHaveLength(1);
  await retype(app, "label:别名 alias", "haiku-night");
  await app.press("role:button[保存路由组]");
  await app.waitFor("text:新建路由组", { state: "gone" });

  const posts = backend.callsTo("POST", "/groups");
  expect(posts).toHaveLength(2);
  const expected: GroupPayload = {
    alias: "haiku-night",
    protocol: "responses",
    enabled: true,
    baseline_prompt_1m: 1,
    baseline_completion_1m: 5,
    max_discount_ratio: 0.3,
    price_mode: "blended",
    failover_ttft_ms: 1800,
    cooldown_sec: 120,
    models: [
      { model_id: "deepseek/deepseek-chat", tier: 1 },
      { model_id: "anthropic/claude-sonnet-4", tier: 2 },
    ],
    filters: {
      min_context_length: 32000,
      allowed_quantizations: ["fp16", "unknown"],
      tools_quantizations: ["fp16"],
      min_uptime: 99,
      max_ttft_p90_ms: 3000,
      min_throughput_p90_tps: 25,
    },
    schedule: {
      grace_buffer_sec: 20,
      valid_from: Date.UTC(2026, 11, 8) / 1000,
      windows: [
        { utc_days: ["sunday"], utc_start: 2200, utc_end: 2400 },
        { utc_days: ["monday"], utc_start: 0, utc_end: 200 },
      ],
    },
    blocked_providers: ["sketchy-gpu"],
  };
  expect(posts[1].body).toEqual(expected);
  expect(app.texts()).toContain("haiku-night");

  await app.press("label:编辑 haiku-night");
  await app.waitFor("编辑路由组 haiku-night");
  await choose(app, "填写用的时区", UTC_PLUS_8);
  expect(app.count("text:/^时间窗 \\d+（/")).toBe(1);
  expect([app.value("label:时间窗 1 开始"), app.value("label:时间窗 1 结束")]).toEqual(["06:00", "10:00"]);
  await choose(app, "填写用的时区", "role:option[/^UTC\\+00:00/]");
  expect([app.value("label:时间窗 1 开始"), app.value("label:时间窗 1 结束")]).toEqual(["22:00", "02:00"]);
  expect(app.value("label:生效时刻 valid_from")).toBe("2026-12-08 00:00");
  await app.press("role:button[保存路由组]");
  await app.waitFor("编辑路由组 haiku-night", { state: "gone" });
  expect(backend.callsTo("PUT", "/groups/2").map((call) => call.body)).toEqual([expected]);
});

test("删除路由组先确认：取消不删，确认后发 DELETE", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);
  await openSection(app, "路由组规则", "groups-page");

  app.onDialog(() => "取消");
  await app.press("label:删除 sonnet-cheap");
  expect(app.dialogs()).toMatchObject([{ title: "删除路由组“sonnet-cheap”？", buttons: ["取消", "删除"] }]);
  expect(backend.calls.filter((call) => call.method === "DELETE")).toEqual([]);

  app.onDialog(() => "删除");
  await app.press("label:删除 sonnet-cheap");
  await app.waitFor("还没有路由组");
  expect(backend.calls.filter((call) => call.method === "DELETE").map((call) => call.path)).toEqual(["/groups/1"]);
  expect(backend.groups).toEqual([]);
});

test("全局设置：不填新密钥时请求体没有 openrouter_api_key，填了才发送", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);
  await openSection(app, "全局设置", "settings-page");

  expect(app.texts()).toContain("sk-or-****cdef");
  expect(app.value("label:新密钥")).toBe("");
  expect(app.value("label:充值手续费乘数 fee_multiplier")).toBe("1.055");
  expect(app.value("label:轮询周期 poll_interval_sec")).toBe("60");
  expect(app.value("label:会话保持 sticky_ttl_sec")).toBe("300");

  await retype(app, "label:充值手续费乘数 fee_multiplier", "abc");
  await app.press("role:button[保存设置]");
  await app.waitFor("填 0.01 到 100 之间的数。");
  expect(backend.callsTo("PUT", "/settings")).toEqual([]);

  await retype(app, "label:充值手续费乘数 fee_multiplier", "1.08");
  await app.press("role:button[保存设置]");
  await app.waitFor("id:settings-saved");
  const first = backend.callsTo("PUT", "/settings")[0].body as Record<string, unknown>;
  expect(first).toEqual({ fee_multiplier: 1.08, poll_interval_sec: 60, allow_null_telemetry: false, sticky_ttl_sec: 300 });
  expect(Object.keys(first)).not.toContain("openrouter_api_key");
  expect(JSON.stringify(first)).not.toContain("****");
  expect(backend.openRouterKey).toBe("sk-or-v1-0123456789abcdef");

  await app.type("label:新密钥", "  sk-or-v1-new-key-9876543210  ");
  await retype(app, "label:轮询周期 poll_interval_sec", "30");
  await retype(app, "label:会话保持 sticky_ttl_sec", "0");
  await app.press("role:switch[允许无测速节点队尾试探 allow_null_telemetry]");
  await app.press("role:button[保存设置]");
  await app.waitFor("sk-or-****3210");
  expect(backend.callsTo("PUT", "/settings")[1].body).toEqual({
    openrouter_api_key: "sk-or-v1-new-key-9876543210",
    fee_multiplier: 1.08,
    poll_interval_sec: 30,
    allow_null_telemetry: true,
    sticky_ttl_sec: 0,
  });
  expect(backend.openRouterKey).toBe("sk-or-v1-new-key-9876543210");
  expect(app.value("label:新密钥")).toBe("");

  await openSection(app, "路由组规则", "groups-page");
  await app.press("label:编辑 sonnet-cheap");
  await app.waitFor("OpenRouter 裸价上限（再除以手续费乘数 1.08）");
  expect(app.texts()).toContain("入 $1.3889 / 出 $6.9444 $/1M");
});

test("没有配置密钥时设置页给出告警", async () => {
  const backend = seededBackend();
  backend.openRouterKey = "";
  const app = await openConsole(backend);
  await signIn(app);
  await openSection(app, "全局设置", "settings-page");
  expect(app.texts()).toContain("未配置 OpenRouter 密钥：代理入口没有可用模型，所有请求返回 503。");
  expect(app.shows("id:api-key-masked")).toBe(false);
});

test("会话中途收到 401 退回锁屏；退出登录清掉已载入的数据", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);

  backend.rejectEveryone = true;
  await app.press("role:button[强制刷新]");
  await app.waitFor("鉴权失败：管理密码已失效或不正确，请重新登录。");
  expect(app.shows("id:dashboard-page")).toBe(false);
  expect(app.shows("role:button[登录]")).toBe(true);

  backend.rejectEveryone = false;
  await signIn(app);
  await app.press("role:button[退出登录]");
  await app.waitFor("role:button[登录]");
  expect(app.shows("id:auth-error")).toBe(false);
  expect(app.texts()).not.toContain("sonnet-cheap");
  const callsAfterLogout = backend.calls.length;
  await advance(app, backend, 12);
  expect(backend.calls.length).toBe(callsAfterLogout);
});

test("重新登录到数据还没返回的后端时，界面不留上一个会话的数据", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);
  await app.press("role:button[退出登录]");
  await app.waitFor("role:button[登录]");

  backend.delayNext("GET", "/groups", 2000);
  backend.delayNext("GET", "/pools/live", 2000);
  backend.delayNext("GET", "/logs", 2000);
  await typePasswordAndLogIn(app);
  await app.waitFor("id:dashboard-page");
  expect(app.texts()).toContain("正在载入看板…");
  expect(app.texts()).not.toContain("sonnet-cheap");
  expect(textAfter(app, "请求流水")).toBe("0 / 0 条，保留最近 200 条");

  await app.waitFor("id:pool-1");
  expect(textAfter(app, "请求流水")).toBe("3 / 3 条，保留最近 200 条");
});

test("强制刷新途中退出登录，晚到的响应不在锁屏上报鉴权失败", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);
  backend.delayNext("POST", "/refresh", 2000);
  await app.press("role:button[强制刷新]");
  await app.press("role:button[退出登录]");
  await app.waitFor("role:button[登录]");
  const callsAfterLogout = backend.calls.length;

  await app.wait(3000);
  expect(app.shows("id:auth-error")).toBe(false);
  expect(app.shows("role:button[登录]")).toBe(true);
  expect(backend.calls.length).toBe(callsAfterLogout);
});

test("强制刷新途中退出又登录，晚到的响应不打断新的登录", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);
  backend.delayNext("POST", "/refresh", 2000);
  await app.press("role:button[强制刷新]");
  await app.press("role:button[退出登录]");
  await app.waitFor("role:button[登录]");

  backend.delayNext("GET", "/settings", 4000);
  await typePasswordAndLogIn(app);
  await app.wait(3000);
  expect(app.shows("id:auth-error")).toBe(false);
  expect(app.shows("id:dashboard-page")).toBe(false);

  await app.waitFor("id:pool-1");
  expect(app.shows("id:auth-error")).toBe(false);
  expect(app.enabled("role:button[强制刷新]")).toBe(true);
});

test("上一个会话的删除失败和看板快照晚到，不改新会话的路由组和看板", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);
  backend.delayNext("GET", "/pools/live", 20_000, {
    status: 200,
    body: { compiled_at: null, next_wake_at: null, next_poll_at: null, poll_interval_sec: 60, now: null, pools: [], cooldowns: [] },
  });
  const loadsBefore = backend.callsTo("GET", "/pools/live").length;
  await advance(app, backend, 5);
  expect(backend.callsTo("GET", "/pools/live")).toHaveLength(loadsBefore + 1);

  await openSection(app, "路由组规则", "groups-page");
  backend.delayNext("DELETE", "/groups/1", 30_000, {
    status: 500,
    body: { error: { code: "internal", message: "数据库写入失败" } },
  });
  app.onDialog(() => "删除");
  await app.press("label:删除 sonnet-cheap");
  await app.press("role:button[退出登录]");
  await signIn(app);

  await app.wait(20_000);
  expect(app.shows("id:pool-1")).toBe(true);
  expect(app.texts()).not.toContain("还没有路由组");

  await openSection(app, "路由组规则", "groups-page");
  await app.wait(10_000);
  expect(app.shows("id:group-1")).toBe(true);
  expect(app.shows("id:notice")).toBe(false);
  expect(backend.groups.map((group) => group.alias)).toEqual(["sonnet-cheap"]);
});

test("强制刷新在途时再按一次不重复发 /refresh", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);
  backend.delayNext("POST", "/refresh", 2000);
  await app.press("role:button[强制刷新]");
  expect(app.enabled("role:button[强制刷新]")).toBe(false);
  await app.press("role:button[强制刷新]").catch(() => {});
  expect(backend.callsTo("POST", "/refresh")).toHaveLength(1);

  await app.waitUntil(() => app.enabled("role:button[强制刷新]"));
  expect(backend.callsTo("POST", "/refresh")).toHaveLength(1);
});

test("回到看板立刻刷新，只在看板上每 5 秒轮询", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);
  const loads = () => [backend.callsTo("GET", "/pools/live").length, backend.callsTo("GET", "/logs").length];
  expect(loads()).toEqual([1, 1]);

  await advance(app, backend, 5);
  expect(loads()).toEqual([2, 2]);

  await openSection(app, "路由组规则", "groups-page");
  await advance(app, backend, 10);
  expect(loads()).toEqual([2, 2]);

  backend.logs = [{ ...backend.logs[0], request_id: "req-5", outcome: "all_candidates_failed", status_code: 503 }, ...backend.logs];
  await openSection(app, "实时看板", "dashboard-page");
  await app.waitFor("503 all_candidates_failed", { timeout: 1000 });
  expect(loads()).toEqual([3, 3]);
});

test("关窗倒计时按本机时钟走，不等下一次快照", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);
  const closing = () => app.texts()[app.texts().indexOf("$0.2954 / $1.1605") + 1];
  expect(closing()).toBe("1h 02m");

  for (let poll = 0; poll < 12; poll += 1) backend.delayNext("GET", "/pools/live", 120_000);
  await advance(app, backend, 60);
  expect(closing()).toBe("1h 01m");
});

test("全局设置：轮询周期小于 5 秒时拦下，不发请求", async () => {
  const backend = seededBackend();
  const app = await openConsole(backend);
  await signIn(app);
  await openSection(app, "全局设置", "settings-page");
  await retype(app, "label:轮询周期 poll_interval_sec", "2");
  await app.press("role:button[保存设置]");
  await app.waitFor("填 5 到 86400 之间的整数。");
  expect(backend.callsTo("PUT", "/settings")).toEqual([]);
});
