import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { setLocale, SUPPORTED_LOCALES } from "@/i18n";
import { formatClock, formatCountdown, formatDay, formatDuration, formatMoment, formatRelativeShort, formatRelativeTime, formatSentTime } from "./timeText";

// Local-time constructors throughout: "today" and "yesterday" are the reader's
// calendar days, so the cases must hold in whatever zone the tests run in.
const at = (y: number, mo: number, d: number, h = 0, mi = 0, s = 0) => new Date(y, mo - 1, d, h, mi, s).getTime();
const NOW = at(2026, 11, 12, 18, 30); // a Thursday

beforeEach(() => setLocale("zh-CN"));
afterEach(() => setLocale("zh-CN"));

describe("a moment written out", () => {
  it("follows the ladder: just now, minutes, today, yesterday, the date", () => {
    expect(formatRelativeTime(NOW - 20_000, NOW)).toBe("刚刚");
    expect(formatRelativeTime(NOW - 59_999, NOW)).toBe("刚刚");
    expect(formatRelativeTime(NOW - 60_000, NOW)).toBe("1 分钟前");
    expect(formatRelativeTime(NOW - 25 * 60_000, NOW)).toBe("25 分钟前");
    expect(formatRelativeTime(NOW - 59 * 60_000 - 59_000, NOW)).toBe("59 分钟前");
    expect(formatRelativeTime(at(2026, 11, 12, 17, 30), NOW)).toBe("今天 17:30");
    expect(formatRelativeTime(at(2026, 11, 12, 9, 5), NOW)).toBe("今天 09:05");
    expect(formatRelativeTime(at(2026, 11, 11, 18, 5), NOW)).toBe("昨天 18:05");
    expect(formatRelativeTime(at(2026, 11, 10, 18, 5), NOW)).toBe("11 月 10 日");
    expect(formatRelativeTime(at(2026, 1, 3, 8, 0), NOW)).toBe("1 月 3 日");
    expect(formatRelativeTime(at(2025, 11, 12, 18, 5), NOW)).toBe("2025 年 11 月 12 日");
  });

  it("never writes the zero-minute phrase a session made this minute used to get", () => {
    for (const age of [0, 1, 999, 30_000, 59_999]) {
      const text = formatRelativeTime(NOW - age, NOW);
      expect(text).toBe("刚刚");
      expect(text).not.toMatch(/0|后/);
      expect(formatRelativeShort(NOW - age, NOW)).toBe("刚刚");
    }
  });

  it("reads a clock that runs ahead as just now, not as the future", () => {
    expect(formatRelativeTime(NOW + 90_000, NOW)).toBe("刚刚");
    expect(formatRelativeShort(NOW + 3 * 3600_000, NOW)).toBe("刚刚");
  });

  it("counts calendar days, not 24-hour spans", () => {
    const justAfterMidnight = at(2026, 11, 12, 0, 20);
    // Forty minutes ago was yesterday, but under an hour still reads in minutes.
    expect(formatRelativeTime(at(2026, 11, 11, 23, 40), justAfterMidnight)).toBe("40 分钟前");
    expect(formatRelativeTime(at(2026, 11, 11, 22, 0), justAfterMidnight)).toBe("昨天 22:00");
    expect(formatRelativeShort(at(2026, 11, 11, 22, 0), justAfterMidnight)).toBe("昨天");
    // Twenty-six hours ago, but two calendar days back.
    expect(formatRelativeTime(at(2026, 11, 10, 23, 50), at(2026, 11, 12, 1, 50))).toBe("11 月 10 日");
  });

  it("is empty for a time that is not one", () => {
    expect(formatRelativeTime(Number.NaN, NOW)).toBe("");
    expect(formatRelativeShort(undefined as never, NOW)).toBe("");
    expect(formatClock(Number.POSITIVE_INFINITY)).toBe("");
  });

  // The workspace's files: every date carries its year, this year's too; the
  // nearer steps (minutes, today, yesterday, a weekday) are as before.
  it("keeps the year on this year's dates when asked to", () => {
    const always = { year: "always" } as const;
    expect(formatRelativeShort(at(2026, 11, 3, 10, 20), NOW, "zh-CN", always)).toBe("2026 年 11 月 3 日");
    expect(formatRelativeShort(at(2025, 12, 31, 9, 0), NOW, "zh-CN", always)).toBe("2025 年 12 月 31 日");
    expect(formatRelativeShort(at(2026, 11, 9, 9, 0), NOW, "zh-CN", always)).toBe("周一");
    expect(formatRelativeShort(at(2026, 11, 11, 9, 0), NOW, "zh-CN", always)).toBe("昨天");
    expect(formatRelativeTime(at(2026, 11, 10, 18, 5), NOW, "zh-CN", always)).toBe("2026 年 11 月 10 日");
    expect(formatRelativeTime(at(2026, 11, 12, 9, 5), NOW, "zh-CN", always)).toBe("今天 09:05");
    expect(formatRelativeShort(at(2026, 11, 3, 10, 20), NOW, "en", always)).toBe("Nov 3, 2026");
    // Without it, this year's dates still leave the year out.
    expect(formatRelativeShort(at(2026, 11, 3, 10, 20), NOW, "zh-CN")).toBe("11 月 3 日");
  });
});

describe("message send time", () => {
  it("keeps the clock time for recent and older messages", () => {
    expect(formatSentTime(NOW - 20_000, NOW)).toBe("今天 18:29");
    expect(formatSentTime(at(2026, 11, 11, 23, 40), at(2026, 11, 12, 0, 20))).toBe("昨天 23:40");
    expect(formatSentTime(at(2026, 11, 10, 18, 5), NOW)).toBe("11 月 10 日 18:05");
    expect(formatSentTime(at(2025, 11, 12, 18, 5), NOW)).toBe("2025 年 11 月 12 日 18:05");
    expect(formatSentTime(NOW, NOW, "en")).toBe("Today 18:30");
  });

  it("omits unavailable or invalid send times", () => {
    for (const ts of [0, NaN, Infinity, Number.MAX_SAFE_INTEGER]) expect(formatSentTime(ts, NOW)).toBe("");
  });
});

describe("a moment in a list row", () => {
  it("follows the short ladder: just now, minutes, hours, yesterday, weekday, date", () => {
    expect(formatRelativeShort(NOW - 5_000, NOW)).toBe("刚刚");
    expect(formatRelativeShort(NOW - 5 * 60_000, NOW)).toBe("5 分钟前");
    expect(formatRelativeShort(NOW - 2 * 3600_000, NOW)).toBe("2 小时前");
    expect(formatRelativeShort(at(2026, 11, 12, 0, 10), NOW)).toBe("18 小时前");
    expect(formatRelativeShort(at(2026, 11, 11, 23, 0), NOW)).toBe("昨天");
    expect(formatRelativeShort(at(2026, 11, 9, 10, 0), NOW)).toBe("周一");
    expect(formatRelativeShort(at(2026, 11, 6, 10, 0), NOW)).toBe("周五");
    expect(formatRelativeShort(at(2026, 11, 5, 10, 0), NOW)).toBe("11 月 5 日");
    expect(formatRelativeShort(at(2026, 11, 3, 10, 0), NOW)).toBe("11 月 3 日");
    expect(formatRelativeShort(at(2025, 12, 31, 10, 0), NOW)).toBe("2025 年 12 月 31 日");
  });
});

describe("a day on its own", () => {
  it("is the date alone, with the year once it is not this one", () => {
    expect(formatDay(at(2026, 11, 12, 9, 5), NOW)).toBe("11 月 12 日");
    expect(formatDay(at(2026, 1, 3, 23, 59), NOW)).toBe("1 月 3 日");
    expect(formatDay(at(2025, 11, 12, 18, 5), NOW)).toBe("2025 年 11 月 12 日");
    expect(formatDay(Number.NaN, NOW)).toBe("");
  });

  it("is written by each language's own calendar", () => {
    expect(formatDay(at(2026, 11, 3), NOW, "en")).toBe("Nov 3");
    expect(formatDay(at(2025, 11, 3), NOW, "en")).toBe("Nov 3, 2025");
    expect(formatDay(at(2026, 11, 3), NOW, "ja")).toBe("11月3日");
  });
});

describe("a length of time", () => {
  it("writes nothing under a second", () => {
    for (const ms of [0, 3, 125, 800, 999]) expect(formatDuration(ms)).toBe("");
  });

  it("writes whole seconds, then minutes and seconds, then hours and minutes", () => {
    expect(formatDuration(1000)).toBe("1 秒");
    expect(formatDuration(1049)).toBe("1 秒");
    expect(formatDuration(16_500)).toBe("16 秒");
    expect(formatDuration(33_700)).toBe("33 秒");
    expect(formatDuration(59_999)).toBe("59 秒");
    expect(formatDuration(60_000)).toBe("1 分");
    expect(formatDuration(65_400)).toBe("1 分 5 秒");
    expect(formatDuration(59 * 60_000 + 59_000)).toBe("59 分 59 秒");
    expect(formatDuration(3600_000)).toBe("1 小时");
    expect(formatDuration(2 * 3600_000 + 3 * 60_000 + 40_000)).toBe("2 小时 3 分");
    expect(formatDuration(26 * 3600_000)).toBe("26 小时");
  });

  it("never carries a decimal point or a millisecond unit", () => {
    for (const ms of [3, 1000, 1049, 1500, 11_000, 33_700, 61_234, 3_723_456]) {
      for (const locale of SUPPORTED_LOCALES) {
        expect(formatDuration(ms, locale)).not.toMatch(/\d[.,]\d|ms/);
      }
    }
  });

  it("is empty for a length that is not one", () => {
    expect(formatDuration(-5)).toBe("");
    expect(formatDuration(Number.NaN)).toBe("");
    expect(formatDuration(undefined as never)).toBe("");
  });
});

describe("a countdown", () => {
  it("keeps minutes and seconds apart and never goes below zero", () => {
    expect(formatCountdown(4 * 60_000 + 52_000)).toBe("4:52");
    expect(formatCountdown(4 * 60_000 + 51_001)).toBe("4:52");
    expect(formatCountdown(59_000)).toBe("0:59");
    expect(formatCountdown(5_000)).toBe("0:05");
    expect(formatCountdown(0)).toBe("0:00");
    expect(formatCountdown(-200)).toBe("0:00");
    expect(formatCountdown(Number.NaN)).toBe("0:00");
  });
});

describe("other languages", () => {
  it("uses each language's own words and leaves dates to Intl", () => {
    const yesterday = at(2026, 11, 11, 18, 5), monday = at(2026, 11, 9, 10, 0), lastYear = at(2025, 11, 3, 10, 0);
    expect(formatRelativeTime(NOW - 5 * 60_000, NOW, "en")).toBe("5 min ago");
    expect(formatRelativeTime(yesterday, NOW, "en")).toBe("Yesterday 18:05");
    expect(formatRelativeShort(NOW - 2 * 3600_000, NOW, "en")).toBe("2 hr ago");
    expect(formatRelativeShort(monday, NOW, "en")).toBe("Monday");
    expect(formatRelativeShort(lastYear, NOW, "en")).toBe("Nov 3, 2025");
    expect(formatDuration(65_400, "en")).toBe("1m 5s");
    expect(formatDuration(16_500, "en")).toBe("16s");

    expect(formatRelativeTime(NOW - 20_000, NOW, "zh-TW")).toBe("剛剛");
    expect(formatRelativeShort(monday, NOW, "zh-TW")).toBe("週一");
    expect(formatRelativeTime(lastYear, NOW, "zh-TW")).toBe("2025 年 11 月 3 日");
    expect(formatDuration(2 * 3600_000 + 3 * 60_000, "zh-TW")).toBe("2 小時 3 分");

    expect(formatRelativeTime(yesterday, NOW, "ja")).toBe("昨日 18:05");
    expect(formatRelativeShort(monday, NOW, "ja")).toBe("月曜日");
    expect(formatDuration(65_400, "ja")).toBe("1 分 5 秒");
    expect(formatRelativeShort(monday, NOW, "ko")).toBe("월요일");
    expect(formatRelativeShort(monday, NOW, "de")).toBe("Montag");
    // A lone weekday is a label: capitalised where the language has capitals.
    expect(formatRelativeShort(monday, NOW, "fr")).toBe("Lundi");
    expect(formatRelativeShort(monday, NOW, "es")).toBe("Lunes");
    expect(formatRelativeTime(NOW - 20_000, NOW, "de")).toBe("Gerade eben");
    expect(formatDuration(65_400, "de")).toBe("1 Min. 5 Sek.");
  });

  it.each(SUPPORTED_LOCALES)("%s: every rung renders, with no leftover placeholder", locale => {
    const samples = [
      formatRelativeTime(NOW - 1000, NOW, locale), formatRelativeTime(NOW - 9 * 60_000, NOW, locale),
      formatRelativeTime(at(2026, 11, 12, 9, 5), NOW, locale), formatRelativeTime(at(2026, 11, 11, 9, 5), NOW, locale),
      formatRelativeTime(at(2026, 3, 2), NOW, locale), formatRelativeTime(at(2024, 3, 2), NOW, locale),
      formatRelativeShort(NOW - 3 * 3600_000, NOW, locale), formatRelativeShort(at(2026, 11, 11), NOW, locale),
      formatRelativeShort(at(2026, 11, 8), NOW, locale),
      formatDuration(5_000, locale), formatDuration(60_000, locale), formatDuration(125_000, locale),
      formatDuration(3600_000, locale), formatDuration(3_723_000, locale),
      formatMoment(NOW, locale), formatClock(NOW, locale),
    ];
    for (const text of samples) {
      expect(text.trim()).not.toBe("");
      expect(text).not.toMatch(/[{}]|timeText\./);
    }
    expect(formatClock(at(2026, 11, 12, 18, 5), locale)).toBe("18:05");
    expect(formatClock(at(2026, 11, 12, 0, 5), locale)).toBe("00:05");
  });

  it("follows the interface language when none is given", () => {
    setLocale("en");
    expect(formatRelativeShort(NOW - 3600_000, NOW)).toBe("1 hr ago");
    setLocale("zh-CN");
    expect(formatRelativeShort(NOW - 3600_000, NOW)).toBe("1 小时前");
  });
});
