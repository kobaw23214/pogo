import { describe, expect, it } from "vitest";
import { composerSuggestions } from "./composerSuggestions";
import { planIntent } from "./composerIntent";
import { readComposerToken, typedUserText } from "./composerTokens";
import {
  REPORT_ALIASES, REPORT_COMMAND, isReportCommand, parseReportRequest, reportArgument, reportCardDays, reportCardPeriod, reportHere, reportPeriod,
  reportRequestLine, reportRequestMessage, reportRequestText, reportStarterCards, withReport, withReportStarters,
} from "./workReport";

// Wednesday 3 December 2026, mid-morning, local time.
const now = new Date(2026, 11, 3, 10, 30);
const t = (key: string, values?: Record<string, unknown>) => `${key}${values ? " " + JSON.stringify(values) : ""}`;

describe("the /report line", () => {
  it("is the command or its alias at the start, and the rest is its period", () => {
    expect(reportArgument("/report")).toBe("");
    expect(reportArgument("  /report   本周 ")).toBe("本周");
    expect(reportArgument("/报表 上周")).toBe("上周");
    expect(reportArgument("/reports week")).toBeNull();
    expect(reportArgument("report week")).toBeNull();
    expect(reportArgument("写个 /report")).toBeNull();
    expect(isReportCommand("/report") && isReportCommand("/报表") && !isReportCommand("/btw")).toBe(true);
  });

  it("is never one of the commands that are refused as prompts", () => {
    expect(planIntent({ text: `${REPORT_COMMAND} week` })).toEqual({ kind: "fill", text: "/report week" });
  });
});

describe("the report card in the box", () => {
  const words = [REPORT_COMMAND, ...REPORT_ALIASES];
  it("is the command as typed, with the period's words after it as its own", () => {
    expect(readComposerToken("/report ", [], ["/compact"], [], words)).toEqual({ kind: "report", name: "/report", body: "", prefix: "/report " });
    expect(readComposerToken("/报表 本周", [], ["/compact"], [], words)).toEqual({ kind: "report", name: "/报表", body: "本周", prefix: "/报表 " });
    expect(readComposerToken("/report 上次发布以来", [], ["/compact"], [], words)?.body).toBe("上次发布以来");
  });

  it("is no card before the space, elsewhere, or for another command", () => {
    expect(readComposerToken("/report", [], ["/compact"], [], words)).toBeNull();
    expect(readComposerToken("/报表 本周", [], ["/compact"], [], [])).toBeNull();
    expect(readComposerToken("/reports week", [], ["/compact"], [], words)).toBeNull();
    expect(readComposerToken("/compact ", [], ["/compact"], [], words)?.kind).toBe("command");
  });
});

describe("the request as sent", () => {
  it("names the period and its days in a tag around the request in the person's words", () => {
    expect(reportRequestMessage("本周", now, t)).toBe(
      '<work-report period="this_week" since="2026-11-30" until="2026-12-03" words="本周">superAssistant.reportWeek {"since":"2026-11-30","until":"2026-12-03","date":"2026-12-03","n":0}</work-report>');
    expect(reportRequestMessage("", now, t)).toMatch(/^<work-report period="today" since="2026-12-03" until="2026-12-03">superAssistant\.reportToday /);
    expect(reportRequestMessage("7d", now, t)).toMatch(/^<work-report period="last_7_days" since="2026-11-27" until="2026-12-03" words="7d">/);
    expect(reportRequestMessage("10天", now, t)).toMatch(/^<work-report since="2026-11-24" until="2026-12-03" words="10天">/);
    expect(reportRequestMessage("上次发布以来", now, t)).toBe('<work-report words="上次发布以来">superAssistant.reportFree {"text":"上次发布以来"}</work-report>');
  });

  it("reads back as what it asked for, its words whatever they hold", () => {
    for (const arg of ["本周", "", "7d", "2026-11-24..2026-11-30", "上次发布以来", 'a "quoted" <b>&</b> word']) {
      const request = parseReportRequest(reportRequestMessage(arg, now, t));
      expect(request).not.toBeNull();
      expect(request!.words).toBe(arg.trim());
      expect(reportRequestLine(request!)).toBe(`/report ${arg.trim()}`);
    }
    expect(parseReportRequest(reportRequestMessage("last week", now, t))).toMatchObject({ period: "last_week", since: "2026-11-23", until: "2026-11-29" });
  });

  it("is no request when it is anything else", () => {
    for (const text of ["生成本周的工作报表", "<work-report>", "看看 <work-report period=\"today\">x</work-report>", "<work-report period=today>x</work-report>"]) {
      expect(parseReportRequest(text)).toBeNull();
    }
    // A period it does not know and days that are not days are not shown.
    expect(parseReportRequest('<work-report period="fortnight" since="12-01" until="2026-12-03">x</work-report>')).toEqual({ period: "", since: "", until: "", words: "", text: "x" });
  });

  it("goes back into the box as its /report line; a skill and other words as they were", () => {
    expect(typedUserText(reportRequestMessage("本周", now, t))).toBe("/report 本周");
    expect(typedUserText(reportRequestMessage("", now, t))).toBe("/report ");
    expect(typedUserText("你好")).toBe("你好");
  });
});

describe("the report card in the conversation", () => {
  it("names the period in the reader's words and shows its days", () => {
    const week = parseReportRequest(reportRequestMessage("本周", now, t))!;
    expect(reportCardPeriod(week, t)).toBe("superAssistant.reportPeriod_this_week");
    expect(reportCardDays(week)).toBe("2026-11-30 – 2026-12-03");
    const today = parseReportRequest(reportRequestMessage("today", now, t))!;
    expect([reportCardPeriod(today, t), reportCardDays(today)]).toEqual(["superAssistant.reportPeriod_today", "2026-12-03"]);
    const range = parseReportRequest(reportRequestMessage("11-24..11-30", now, t))!;
    expect([reportCardPeriod(range, t), reportCardDays(range)]).toEqual(["", "2026-11-24 – 2026-11-30"]);
    const free = parseReportRequest(reportRequestMessage("上次发布以来", now, t))!;
    expect([reportCardPeriod(free, t), reportCardDays(free), free.words]).toEqual(["", "", "上次发布以来"]);
  });
});

describe("reportPeriod", () => {
  const span = (since: string, until: string) => ({ since, until });
  it("reads the named periods, a week from Monday", () => {
    for (const word of ["", "today", "今天", "TODAY"]) expect(reportPeriod(word, now)).toMatchObject({ kind: "today", ...span("2026-12-03", "2026-12-03") });
    for (const word of ["yesterday", "昨天"]) expect(reportPeriod(word, now)).toMatchObject({ kind: "yesterday", ...span("2026-12-02", "2026-12-02") });
    for (const word of ["week", "this week", "本周", "这周", "本週"]) expect(reportPeriod(word, now)).toMatchObject({ kind: "week", ...span("2026-11-30", "2026-12-03") });
    for (const word of ["last week", "上周"]) expect(reportPeriod(word, now)).toMatchObject({ kind: "lastWeek", ...span("2026-11-23", "2026-11-29") });
    for (const word of ["month", "本月", "这个月"]) expect(reportPeriod(word, now)).toMatchObject({ kind: "month", ...span("2026-12-01", "2026-12-03") });
    for (const word of ["last month", "上个月", "上月"]) expect(reportPeriod(word, now)).toMatchObject({ kind: "lastMonth", ...span("2026-11-01", "2026-11-30") });
    // A Sunday is the last day of its week.
    expect(reportPeriod("week", new Date(2026, 11, 6, 22))).toMatchObject(span("2026-11-30", "2026-12-06"));
    // January's last month is the previous year's December.
    expect(reportPeriod("last month", new Date(2027, 0, 5))).toMatchObject(span("2026-12-01", "2026-12-31"));
  });

  it("reads a number of days, today included, up to the server's limit", () => {
    for (const word of ["7d", "7 days", "7天", "近7天", "最近 7 天", "过去7天", "last 7 days"]) {
      expect(reportPeriod(word, now)).toEqual({ kind: "days", days: 7, ...span("2026-11-27", "2026-12-03") });
    }
    expect(reportPeriod("1d", now)).toMatchObject(span("2026-12-03", "2026-12-03"));
    expect(reportPeriod("31d", now)).toMatchObject({ days: 31 });
    expect(reportPeriod("32d", now)).toBeNull();
    expect(reportPeriod("0d", now)).toBeNull();
  });

  it("reads a day or a range of days, and nothing that is not one", () => {
    for (const range of ["2026-11-24..2026-11-30", "2026-11-24 至 2026-11-30", "2026-11-24 to 2026-11-30", "2026-11-24~2026-11-30", "11-24..11-30"]) {
      expect(reportPeriod(range, now)).toEqual({ kind: "range", ...span("2026-11-24", "2026-11-30") });
    }
    expect(reportPeriod("2026-11-30", now)).toEqual({ kind: "range", ...span("2026-11-30", "2026-11-30") });
    expect(reportPeriod("2026-02-30", now)).toBeNull();
    expect(reportPeriod("2026-11-30..2026-11-24", now)).toBeNull();
    expect(reportPeriod("上次发布以来", now)).toBeNull();
  });
});

describe("reportRequestText", () => {
  it("writes the request out with its days, in the reader's words", () => {
    expect(reportRequestText("", now, t)).toBe('superAssistant.reportToday {"since":"2026-12-03","until":"2026-12-03","date":"2026-12-03","n":0}');
    expect(reportRequestText("本周", now, t)).toContain('superAssistant.reportWeek {"since":"2026-11-30","until":"2026-12-03"');
    expect(reportRequestText("7d", now, t)).toContain('"n":7');
    expect(reportRequestText("2026-11-30", now, t)).toBe('superAssistant.reportDay {"date":"2026-11-30"}');
    expect(reportRequestText("2026-11-24..2026-11-30", now, t)).toContain("superAssistant.reportRange");
  });

  it("passes anything else on as written", () => {
    expect(reportRequestText(" 上次发布以来 ", now, t)).toBe('superAssistant.reportFree {"text":"上次发布以来"}');
  });
});

describe("where the report is offered", () => {
  const commands = [{ name: "/compact" }, { name: "/btw" }, { name: REPORT_COMMAND }];
  it("is the account's own assistant page, outside group chats", () => {
    expect(reportHere({ superAgent: true, room: false })).toBe(true);
    expect(reportHere({ superAgent: true, room: true })).toBe(false);
    expect(reportHere({ superAgent: false, room: false })).toBe(false);
    expect(withReport(commands, true).map(c => c.name)).toEqual(["/compact", "/btw", "/report"]);
    expect(withReport(commands, false).map(c => c.name)).toEqual(["/compact", "/btw"]);
  });

  it("is found in the menu by its name or its alias, and writes its name", () => {
    const report = { name: REPORT_COMMAND, label: "报表", description: "d", noChip: true, aliases: ["/报表"] };
    const entry = { label: "Skill", description: "s" };
    for (const typed of ["/re", "/报", "/报表"]) {
      const rows = composerSuggestions(typed, [report], [], entry);
      expect(rows.filter(r => r.kind === "command").map(r => [r.label, r.value, r.noChip])).toEqual([["报表", "/report ", true]]);
    }
    expect(composerSuggestions("/周", [report], [], entry).filter(r => r.kind === "command")).toEqual([]);
    expect(composerSuggestions("/简", [report], [], entry).filter(r => r.kind === "command")).toEqual([]);
  });

  it("offers today's and this week's report on the empty page, filling the box", () => {
    expect(reportStarterCards(t).map(c => [c.title, c.prompt])).toEqual([
      ["superAssistant.reportStarterToday", "/report today"],
      ["superAssistant.reportStarterWeek", "/report week"],
    ]);
  });

  it("puts the week's report in place of the assistant's own suggestion that asks the same", () => {
    const own = [
      { title: "我最近在各个 Agent 里都做了些什么？", prompt: "我最近在各个 Agent 里都做了些什么？" },
      { title: "帮我找一下之前让 Agent 写过的那份东西", prompt: "帮我找一下之前让 Agent 写过的那份东西" },
      { title: "这件事该交给哪个 Agent？帮我安排一下：", prompt: "这件事该交给哪个 Agent？帮我安排一下：" },
    ];
    expect(withReportStarters(own, t).map(c => c.prompt)).toEqual(["/report week", own[1].prompt, own[2].prompt]);
    expect(withReportStarters([], t).map(c => c.prompt)).toEqual(["/report today", "/report week"]);
  });
});
