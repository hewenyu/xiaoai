import { describe, expect, test } from "nsh/test";
import {
  formatClock,
  formatOffset,
  type LocalWindow,
  localToUtcWindows,
  localWindowError,
  parseClock,
  parseOffset,
  unixToZoned,
  type UtcWindow,
  utcToLocalWindows,
  WEEKDAYS,
  zonedToUnix,
} from "./schedule";

const UTC_PLUS_8 = 480;
const UTC_MINUS_8 = -480;
const UTC_PLUS_5_30 = 330;

const clock = (text: string) => {
  const minutes = parseClock(text);
  if (minutes === null) throw new Error(`不是 HH:MM：${text}`);
  return minutes;
};

const local = (days: LocalWindow["days"], start: string, end: string): LocalWindow => ({
  days,
  start: clock(start),
  end: clock(end),
});

const MINUTES_PER_WEEK = 7 * 1440;
const SAMPLE_STEP = 5;

function inLocalWindows(windows: LocalWindow[], localWeekMinute: number): boolean {
  return windows.some((window) =>
    window.days.some((day) => {
      const start = WEEKDAYS.indexOf(day) * 1440 + window.start;
      const length = window.end > window.start ? window.end - window.start : window.end + 1440 - window.start;
      const sinceStart = (((localWeekMinute - start) % MINUTES_PER_WEEK) + MINUTES_PER_WEEK) % MINUTES_PER_WEEK;
      return sinceStart < length;
    }),
  );
}

function inUtcWindows(windows: UtcWindow[], utcWeekMinute: number): boolean {
  const day = WEEKDAYS[Math.floor(utcWeekMinute / 1440)];
  const minute = utcWeekMinute % 1440;
  const hhmm = Math.floor(minute / 60) * 100 + (minute % 60);
  return windows.some(
    (window) => (window.utc_days ?? []).includes(day) && hhmm >= (window.utc_start ?? 0) && hhmm < (window.utc_end ?? 2400),
  );
}

function expectSameInstants(windows: LocalWindow[], offsetMinutes: number) {
  const utc = localToUtcWindows(windows, offsetMinutes);
  for (const window of utc) {
    expect(window.utc_start! < window.utc_end!).toBe(true);
    expect(window.utc_end! <= 2400).toBe(true);
  }
  for (let utcMinute = 0; utcMinute < MINUTES_PER_WEEK; utcMinute += SAMPLE_STEP) {
    const localMinute = (((utcMinute + offsetMinutes) % MINUTES_PER_WEEK) + MINUTES_PER_WEEK) % MINUTES_PER_WEEK;
    if (inUtcWindows(utc, utcMinute) !== inLocalWindows(windows, localMinute)) {
      throw new Error(`UTC 周内第 ${utcMinute} 分钟的生效状态和本地窗口不一致`);
    }
  }
}

describe("本地窗口换算成 UTC 子窗口", () => {
  test("UTC+8 周一 06:00–10:00 拆成周日 22:00–24:00 和周一 00:00–02:00", () => {
    expect(localToUtcWindows([local(["monday"], "06:00", "10:00")], UTC_PLUS_8)).toEqual([
      { utc_days: ["sunday"], utc_start: 2200, utc_end: 2400 },
      { utc_days: ["monday"], utc_start: 0, utc_end: 200 },
    ]);
  });

  test("UTC+8 周日 06:00–10:00 的前半段落在周六", () => {
    expect(localToUtcWindows([local(["sunday"], "06:00", "10:00")], UTC_PLUS_8)).toEqual([
      { utc_days: ["saturday"], utc_start: 2200, utc_end: 2400 },
      { utc_days: ["sunday"], utc_start: 0, utc_end: 200 },
    ]);
  });

  test("UTC+8 不跨 UTC 零点时只有一个窗口", () => {
    expect(localToUtcWindows([local(["monday", "friday"], "09:00", "18:00")], UTC_PLUS_8)).toEqual([
      { utc_days: ["monday", "friday"], utc_start: 100, utc_end: 1000 },
    ]);
  });

  test("UTC+8 工作日窗口的两段各带五天", () => {
    const weekdays: LocalWindow["days"] = ["monday", "tuesday", "wednesday", "thursday", "friday"];
    expect(localToUtcWindows([local(weekdays, "06:00", "10:00")], UTC_PLUS_8)).toEqual([
      { utc_days: ["sunday", "monday", "tuesday", "wednesday", "thursday"], utc_start: 2200, utc_end: 2400 },
      { utc_days: ["monday", "tuesday", "wednesday", "thursday", "friday"], utc_start: 0, utc_end: 200 },
    ]);
  });

  test("UTC-8 周一 14:00–18:00 跨到 UTC 周二零点之后", () => {
    expect(localToUtcWindows([local(["monday"], "14:00", "18:00")], UTC_MINUS_8)).toEqual([
      { utc_days: ["monday"], utc_start: 2200, utc_end: 2400 },
      { utc_days: ["tuesday"], utc_start: 0, utc_end: 200 },
    ]);
  });

  test("UTC-8 周六 20:00–23:00 整体落在 UTC 周日", () => {
    expect(localToUtcWindows([local(["saturday"], "20:00", "23:00")], UTC_MINUS_8)).toEqual([
      { utc_days: ["sunday"], utc_start: 400, utc_end: 700 },
    ]);
  });

  test("结束在本地 24:00 的窗口不产生空的第二段", () => {
    expect(localToUtcWindows([local(["monday"], "16:00", "24:00")], UTC_MINUS_8)).toEqual([
      { utc_days: ["tuesday"], utc_start: 0, utc_end: 800 },
    ]);
  });

  test("本地跨夜窗口按次日结束换算", () => {
    expect(localToUtcWindows([local(["friday"], "22:00", "02:00")], 0)).toEqual([
      { utc_days: ["friday"], utc_start: 2200, utc_end: 2400 },
      { utc_days: ["saturday"], utc_start: 0, utc_end: 200 },
    ]);
  });

  test("半小时时区按分钟换算", () => {
    expect(localToUtcWindows([local(["wednesday"], "05:00", "07:00")], UTC_PLUS_5_30)).toEqual([
      { utc_days: ["tuesday"], utc_start: 2330, utc_end: 2400 },
      { utc_days: ["wednesday"], utc_start: 0, utc_end: 130 },
    ]);
  });

  test("没有窗口时得到空数组", () => {
    expect(localToUtcWindows([], UTC_PLUS_8)).toEqual([]);
  });

  test("换算前后每个时刻的生效状态相同", () => {
    const cases: LocalWindow[][] = [
      [local(["monday"], "06:00", "10:00")],
      [local(["sunday", "saturday"], "00:00", "24:00")],
      [local(["friday"], "22:00", "02:00"), local(["tuesday", "thursday"], "12:15", "13:45")],
      [local(["sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"], "23:00", "01:00")],
    ];
    for (const windows of cases) {
      for (const offset of [UTC_PLUS_8, UTC_MINUS_8, UTC_PLUS_5_30, 0, 14 * 60, -12 * 60]) {
        expectSameInstants(windows, offset);
      }
    }
  });

  test("不能换算的窗口抛出原因", () => {
    expect(() => localToUtcWindows([local([], "06:00", "10:00")], 0)).toThrow("至少勾选一天");
    expect(() => localToUtcWindows([local(["monday"], "06:00", "06:00")], 0)).toThrow("不能相同");
    expect(localWindowError(local(["monday"], "24:00", "02:00"))).toBe("开始时间不能是 24:00");
    expect(localWindowError(local(["monday"], "22:00", "00:00"))).toBe("结束时间写 24:00，不写 00:00");
    expect(localWindowError(local(["monday"], "06:00", "10:00"))).toBeNull();
  });
});

describe("UTC 子窗口还原成本地窗口", () => {
  test("跨零点拆出的两段合并回 UTC+8 周一 06:00–10:00", () => {
    const stored: UtcWindow[] = [
      { utc_days: ["sunday"], utc_start: 2200, utc_end: 2400 },
      { utc_days: ["monday"], utc_start: 0, utc_end: 200 },
    ];
    expect(utcToLocalWindows(stored, UTC_PLUS_8)).toEqual([local(["monday"], "06:00", "10:00")]);
  });

  test("同样的两段按 UTC 查看是一个跨夜窗口", () => {
    const stored: UtcWindow[] = [
      { utc_days: ["sunday"], utc_start: 2200, utc_end: 2400 },
      { utc_days: ["monday"], utc_start: 0, utc_end: 200 },
    ];
    expect(utcToLocalWindows(stored, 0)).toEqual([local(["sunday"], "22:00", "02:00")]);
  });

  test("周六 22:00–24:00 与周日 00:00–02:00 绕过周末合并", () => {
    const stored: UtcWindow[] = [
      { utc_days: ["sunday"], utc_start: 0, utc_end: 200 },
      { utc_days: ["saturday"], utc_start: 2200, utc_end: 2400 },
    ];
    expect(utcToLocalWindows(stored, UTC_PLUS_8)).toEqual([local(["sunday"], "06:00", "10:00")]);
  });

  test("UTC-8 的两段合并回周一 14:00–18:00", () => {
    const stored: UtcWindow[] = [
      { utc_days: ["monday"], utc_start: 2200, utc_end: 2400 },
      { utc_days: ["tuesday"], utc_start: 0, utc_end: 200 },
    ];
    expect(utcToLocalWindows(stored, UTC_MINUS_8)).toEqual([local(["monday"], "14:00", "18:00")]);
  });

  test("不相接的多个窗口各自保留", () => {
    const stored: UtcWindow[] = [
      { utc_days: ["monday"], utc_start: 100, utc_end: 300 },
      { utc_days: ["monday"], utc_start: 600, utc_end: 900 },
      { utc_days: ["wednesday"], utc_start: 100, utc_end: 300 },
    ];
    expect(utcToLocalWindows(stored, UTC_PLUS_8)).toEqual([
      local(["monday", "wednesday"], "09:00", "11:00"),
      local(["monday"], "14:00", "17:00"),
    ]);
  });

  test("缺省的星期是每天，缺省或为 0 的 utc_end 是 24:00，星期接受缩写和大写", () => {
    expect(utcToLocalWindows([{ utc_start: 1200, utc_end: 0 }], 0)).toEqual([
      local(["sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"], "12:00", "24:00"),
    ]);
    expect(utcToLocalWindows([{ utc_days: ["Mon", " TUE "], utc_start: 900 }], 0)).toEqual([
      local(["monday", "tuesday"], "09:00", "24:00"),
    ]);
  });

  test("恰好 24 小时但不从本地零点开始的窗口在本地零点拆开，往返后不变", () => {
    const stored: UtcWindow[] = [{ utc_days: ["monday"], utc_start: 0, utc_end: 2400 }];
    const restored = utcToLocalWindows(stored, UTC_PLUS_8);
    expect(restored).toEqual([local(["monday"], "08:00", "24:00"), local(["tuesday"], "00:00", "08:00")]);
    expect(restored.map(localWindowError)).toEqual([null, null]);
    expect(localToUtcWindows(restored, UTC_PLUS_8)).toEqual(stored);
  });

  test("全周生效还原成每天 00:00–24:00", () => {
    expect(utcToLocalWindows([{}], UTC_PLUS_8)).toEqual([
      local(["sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"], "00:00", "24:00"),
    ]);
  });

  test("本地窗口经 UTC 往返后不变", () => {
    const cases: LocalWindow[][] = [
      [local(["monday", "tuesday", "wednesday", "thursday", "friday"], "06:00", "10:00")],
      [local(["sunday"], "00:00", "24:00")],
      [local(["friday"], "22:00", "02:00")],
      [local(["tuesday", "thursday"], "12:15", "13:45"), local(["saturday"], "20:00", "23:30")],
    ];
    for (const windows of cases) {
      for (const offset of [UTC_PLUS_8, UTC_MINUS_8, UTC_PLUS_5_30, 0]) {
        expect(utcToLocalWindows(localToUtcWindows(windows, offset), offset)).toEqual(windows);
      }
    }
  });
});

describe("时刻与时区偏移的文本", () => {
  test("parseClock 接受 00:00 到 24:00", () => {
    expect(parseClock("06:30")).toBe(390);
    expect(parseClock("24:00")).toBe(1440);
    expect(parseClock("6:05")).toBe(365);
    expect(parseClock("24:01")).toBeNull();
    expect(parseClock("12:60")).toBeNull();
    expect(parseClock("noon")).toBeNull();
    expect(formatClock(1440)).toBe("24:00");
    expect(formatClock(65)).toBe("01:05");
  });

  test("parseOffset 和 formatOffset 互逆", () => {
    expect(parseOffset("+08:00")).toBe(480);
    expect(parseOffset("UTC-8")).toBe(-480);
    expect(parseOffset("+0530")).toBe(330);
    expect(parseOffset("+15:00")).toBeNull();
    expect(parseOffset("08:00")).toBeNull();
    expect(formatOffset(480)).toBe("UTC+08:00");
    expect(formatOffset(-210)).toBe("UTC-03:30");
    expect(formatOffset(0)).toBe("UTC+00:00");
  });

  test("zonedToUnix 按偏移解释本地时刻", () => {
    const utcMidnight = Date.UTC(2026, 11, 8) / 1000;
    expect(zonedToUnix("2026-12-08 08:00", UTC_PLUS_8)).toBe(utcMidnight);
    expect(zonedToUnix("2026-12-07 16:00", UTC_MINUS_8)).toBe(utcMidnight);
    expect(zonedToUnix("2026-12-08T00:00", 0)).toBe(utcMidnight);
    expect(zonedToUnix("2026-02-30 08:00", 0)).toBeNull();
    expect(zonedToUnix("2026-12-08 24:00", 0)).toBeNull();
    expect(zonedToUnix("明天", 0)).toBeNull();
    expect(unixToZoned(utcMidnight, UTC_PLUS_8)).toBe("2026-12-08 08:00");
    expect(unixToZoned(utcMidnight, UTC_MINUS_8)).toBe("2026-12-07 16:00");
  });
});
