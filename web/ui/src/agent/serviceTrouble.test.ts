import { beforeEach, describe, expect, it } from "vitest";
import { computed, createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import { SUPPORTED_LOCALES } from "@/i18n/locales";
import TaskNotice from "@/components/TaskNotice.vue";
import { webServicesPanelKey } from "@/components/web-services/panelKey";
import type { WebServicesPanel } from "@/components/web-services/useWebServicesPanel";
import { troubleHeadline, troubleLines } from "@/components/web-services/troubleWords";
import { hostNoticeLines, serviceTroubleWords } from "./hostNotices";
import { isTaskNotification, parseTaskNotification } from "./timeline";

// What web/web_units_wake.go writes when a standing service runs into trouble
// and its Agent is asked to look into it: fields for the page, words for the model.
function serviceNote(event: string, extra: string[] = [], reason = '"SERVICE_OUT_OF_MEMORY: the service ran out of memory"', after: string[] = []): string {
  return [
    "<task-notification>",
    "[SYSTEM NOTIFICATION - NOT USER INPUT] Something went wrong with a standing Web service on you, and nobody asked you about it: its owner may be away and cannot confirm anything now.",
    "Web service: wu_1", `Name: ${JSON.stringify("请假")}`, `Event: ${event}`, "Version: 5", ...extra, "At: 2026-11-27T04:12:33Z",
    ...(reason ? [`Reason: ${reason}`] : []),
    ...after,
    "What happened: it stopped, nobody stopped it, and it is not started again by itself.",
    "What to do:",
    "1. Look first, changing nothing: web_service status and logs of this service, and its builds; checkout to read its source.",
    "3. Nobody may confirm anything soon: what only the owner may do is refused, or kept as a request for them to decide in the service's panel.",
    "Answer in the language the owner uses with you; in a new conversation, in Chinese (Simplified).",
    "</task-notification>",
  ].join("\n");
}

beforeEach(async () => { await setLocale("zh-CN"); });

describe("a service's note", () => {
  it("is read for what happened to which service, and when", () => {
    expect(isTaskNotification(serviceNote("gave-up"))).toBe(true);
    expect(parseTaskNotification(serviceNote("rolled-back", ["Running: 4", "Build: b_7"]))).toEqual({
      id: "wu_1", kind: "service", brief: "请假", failed: true,
      service: { unit: "wu_1", name: "请假", event: "rolled-back", version: "v5.0.0", running: "v4.0.0", at: "2026-11-27T04:12:33Z", build: "b_7", reason: { code: "SERVICE_OUT_OF_MEMORY", message: "the service ran out of memory" } },
    });
    // A note names versions by what they are called; one from before labels, by number, as above.
    const labelled = serviceNote("rolled-back", ["Running: v2.0.0"]).replace("Version: 5", "Version: v2.1.0");
    expect(parseTaskNotification(labelled)?.service).toMatchObject({ version: "v2.1.0", running: "v2.0.0" });
    expect(parseTaskNotification(serviceNote("rolled-back").replace("Version: 5", "Version: v2.1"))?.service).not.toHaveProperty("version");
    expect(parseTaskNotification(serviceNote("gave-up", [], ""))?.service?.reason).toBeUndefined();
    expect(parseTaskNotification(serviceNote("gave-up", [], '"START_FAILED"'))?.service?.reason).toEqual({ code: "START_FAILED", message: "" });
    // A name that is not a JSON string is no service's note.
    expect(parseTaskNotification(serviceNote("gave-up").replace('Name: "请假"', "Name: 请假"))?.kind).not.toBe("service");
  });
  it("is read for its numbers, who asked, and whether its owner was there", () => {
    const service = parseTaskNotification(serviceNote("gave-up", [], undefined, ['Details: {"memory_mib":512,"restarts":5}', "Asked by: owner", "Owner present: yes"]))?.service;
    expect(service).toMatchObject({ byOwner: true, present: true, reason: { code: "SERVICE_OUT_OF_MEMORY", details: { memory_mib: 512, restarts: 5 } } });
    // What is not a number of these two is left out; a note without them has none.
    expect(parseTaskNotification(serviceNote("gave-up", [], undefined, ['Details: {"memory_mib":"512","restarts":-1,"secret":3}']))?.service?.reason?.details).toBeUndefined();
    expect(parseTaskNotification(serviceNote("gave-up"))?.service).not.toHaveProperty("present");
  });
  it("says what became of it as the boards do (56, 61)", () => {
    const of = (event: string, running?: string) => serviceTroubleWords({ unit: "wu_1", name: "请假", event, version: "v8.0.0", ...(running ? { running } : {}) });
    expect([of("gave-up"), of("rolled-back", "v7.1.0"), of("rolled-back"), of("restore-interrupted"), of("not-used"), of("from-later")]).toEqual([
      "停了，没有再拉起", "v8.0.0 没启动起来，已退回 v7.1.0", "新的一版没启动起来，已退回", "恢复数据被打断，服务停着", "v8.0.0 没换上", "停了，没有再拉起",
    ]);
    expect(troubleHeadline({ event: "not-used" })).toBe("新的一版没换上");
  });
  it("says why, then the numbers", () => {
    const memory = { code: "SERVICE_OUT_OF_MEMORY", message: "", details: { memory_mib: 512, restarts: 5 } };
    expect(troubleLines({ event: "gave-up", version: "v7.0.0", reason: memory })).toEqual(["内存不够，被停掉了（上限 512 MB）。", "v7.0.0，自动重启了 5 次都没起来。"]);
    expect(troubleLines({ event: "gave-up", version: "v7.0.0", reason: { code: "SERVICE_EXITED", message: "" } })).toEqual(["自己退出了。", "v7.0.0。"]);
    expect(troubleLines({ event: "rolled-back", version: "v8.0.0", running: "v7.0.0", reason: { code: "HEALTH_CHECK_FAILED", message: "" } })).toEqual(["健康检查没过。", "v7.0.0 照常运行。"]);
    expect(troubleLines({ event: "not-used", version: "v8.0.0", running: "v7.0.0", reason: { code: "BUILD_FAILED", message: "" } })).toEqual(["构建没过。", "v7.0.0 照常运行。"]);
    expect(troubleLines({ event: "restore-interrupted", version: "v7.0.0" })).toEqual(["Pogo 重启时打断了恢复。数据要你在面板里重新恢复一次。"]);
  });
  it("is one line where it joins a run", () => {
    expect(hostNoticeLines(serviceNote("gave-up"))).toMatchObject([{ kind: "service", what: "Web 服务出了问题", target: "请假 · 停了，没有再拉起", failed: true }]);
  });
  it("has words in every language", async () => {
    for (const locale of SUPPORTED_LOCALES) {
      await setLocale(locale);
      const reason = { code: "SERVICE_OUT_OF_MEMORY", message: "", details: { memory_mib: 512, restarts: 5 } };
      const words = [
        ...["gave-up", "rolled-back", "not-used", "restore-interrupted"].flatMap(event => [troubleHeadline({ event, version: "v8.0.0", running: "v7.0.0" }), ...troubleLines({ event, version: "v8.0.0", running: "v7.0.0", reason })]),
        ...["calledAway", "calledHere", "askedAway", "askedHere", "calledRestore", "inPanel", "inPanelLabel", "settings", "settingsLabel", "more", "region"].map(key => i18n.global.t(`webServicePanel.trouble.${key}`, { agent: "A", name: "n" })),
      ];
      for (const word of words) expect(word, locale).not.toMatch(/webServicePanel\.|\{/);
    }
  });
});

function render(text: string, panel = false): Promise<string> {
  const app = createSSRApp({ render: () => h(TaskNotice, { text }) }).use(i18n);
  if (panel) app.provide(webServicesPanelKey, { reveal: () => true, agentName: computed(() => "代码讲解") } as unknown as WebServicesPanel);
  return renderToString(app);
}

describe("a service's trouble in the conversation its Agent looks into it in (61 C)", () => {
  it("says which, what became of it, when, why with the numbers, and who asked; never the words for the model", async () => {
    const html = await render(serviceNote("gave-up", [], undefined, ['Details: {"memory_mib":512,"restarts":5}']), true);
    expect(html).toContain('data-testid="service-trouble"');
    expect(html).toContain('data-event="gave-up"');
    // A warning: only a restore cut short is red.
    expect(html).toMatch(/class="svc"/);
    for (const shown of ["Pogo 的说明", "请假", "停了，没有再拉起", "内存不够，被停掉了（上限 512 MB）。", "v5.0.0，自动重启了 5 次都没起来。", 'datetime="2026-11-27T04:12:33Z"', "Pogo 叫代码讲解来排查。你不在也没关系：要动服务的事它只会提出，等你回来定。", "在面板里看", "打开设置", 'aria-label="在面板里看请假"', 'aria-label="打开请假的排查设置"', "</h2>"]) expect(html).toContain(shown);
    for (const hidden of ["SYSTEM NOTIFICATION", "What to do", "web_service", "propose", "Answer in", "wu_1"]) expect(html).not.toContain(hidden);
  });
  it("has nowhere to lead without the panel", async () => {
    const html = await render(serviceNote("gave-up"));
    expect(html).not.toContain("service-trouble-panel");
    expect(html).toContain("Pogo 叫Agent来排查");
  });
  it("says that its owner, who is there, answers what needs them", async () => {
    expect(await render(serviceNote("gave-up", [], undefined, ["Owner present: yes"]), true)).toContain("Pogo 叫代码讲解来排查。要动服务的事它会先问你。");
    expect(await render(serviceNote("gave-up", [], undefined, ["Asked by: owner"]), true)).toContain("你让代码讲解来排查。要动服务的事它只会提出，等你来定。");
    expect(await render(serviceNote("gave-up", [], undefined, ["Asked by: owner", "Owner present: yes"]), true)).toContain("你让代码讲解来排查。要动服务的事它会先问你。");
  });
  it("is a warning for a service that still runs", async () => {
    const back = await render(serviceNote("rolled-back", ["Running: 4"], '"HEALTH_CHECK_FAILED: no answer"'), true);
    for (const shown of ["v5.0.0 没启动起来，已退回 v4.0.0", "健康检查没过。", "v4.0.0 照常运行。"]) expect(back).toContain(shown);
    const unused = await render(serviceNote("not-used", ["Running: 4", "Build: b_7"], '"BUILD_FAILED: go build failed"'), true);
    for (const shown of ["v5.0.0 没换上", "构建没过。", "v4.0.0 照常运行。"]) expect(unused).toContain(shown);
  });
  it("is red for data whose putting back was cut short, and says what to do", async () => {
    const html = await render(serviceNote("restore-interrupted", [], ""), true);
    expect(html).toMatch(/class="(restore svc|svc restore)"/);
    for (const shown of ["恢复数据被打断，服务停着", "Pogo 重启时打断了恢复。数据要你在面板里重新恢复一次。", "Pogo 叫代码讲解来看看。数据只能你在面板里恢复。"]) expect(html).toContain(shown);
  });
});
