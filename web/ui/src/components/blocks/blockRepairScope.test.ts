import { existsSync, readFileSync } from "node:fs";
import { dirname, relative, resolve } from "node:path";
import { describe, expect, it } from "vitest";
import { defineComponent, h, inject } from "vue";
import { i18n } from "@/i18n";
import TaskNotice from "../TaskNotice.vue";
import { click, flat, mountComponent } from "../websiteComponentTestHarness";
import { blockRepairScopeKey, NoRepairScope } from "./blockRepair";

// Which texts the page draws as Markdown where a block that does not draw may
// be sent to be written again: under the conversation (AgentConversation.vue)
// and under another member's Agent in a room (RoomPeerExchange.vue), which
// provide blockRepairScopeKey. The server writes a block again only when its
// text is in that conversation (web/diagram_repair.go, diagramRepairSourceKnown);
// so every text drawn there, by MarkdownView or by AnswerText around it, is
// either one the server finds there as the page draws it, or drawn with no
// conversation to ask under. The lists are pinned: a new one has to be put on
// one side or the other.
const SRC = resolve("src");
const ROOTS = ["views/agent/AgentConversation.vue", "components/rooms/RoomPeerExchange.vue"];

function resolveImport(from: string, spec: string): string | null {
  let path = spec.startsWith("@/") ? resolve(SRC, spec.slice(2)) : spec.startsWith(".") ? resolve(dirname(from), spec) : null;
  if (!path) return null;
  if (!path.endsWith(".vue") && existsSync(path + ".vue")) path += ".vue";
  return path.endsWith(".vue") && existsSync(path) ? path : null;
}

/** Every component a root may mount, by the .vue files it imports, statically or not. */
function mountable(): string[] {
  const seen = new Set<string>();
  const visit = (file: string) => {
    if (seen.has(file)) return;
    seen.add(file);
    for (const match of readFileSync(file, "utf8").matchAll(/(?:from\s+|import\(\s*)["']([^"']+)["']/g)) {
      const target = resolveImport(file, match[1]!);
      if (target) visit(target);
    }
  };
  ROOTS.forEach((root) => visit(resolve(SRC, root)));
  return [...seen];
}

/**
 * Each Markdown drawing that is not passive: file and the text it draws, on
 * one side or the other. A drawing has no conversation to ask under when its
 * component provides none (provide(blockRepairScopeKey, null)), when it is
 * marked unsaved, or when it stands inside NoRepairScope; the way is named
 * after it.
 */
function drawings(): { scoped: string[]; unscoped: string[] } {
  const scoped: string[] = [];
  const unscoped: string[] = [];
  for (const file of mountable()) {
    const name = relative(SRC, file);
    // AnswerText is MarkdownView with an answer's typography, its props passed through.
    if (name === "components/AnswerText.vue") continue;
    const source = readFileSync(file, "utf8");
    const providesNone = /provide\(blockRepairScopeKey, null\)/.test(source);
    const without = [...source.matchAll(/<NoRepairScope\b[^>]*>[\s\S]*?<\/NoRepairScope>/g)].map((match) => [match.index, match.index + match[0].length] as const);
    for (const tag of source.matchAll(/<(MarkdownView|AnswerText)\b([^>]*?)\/?>/gs)) {
      const attributes = tag[2]!;
      if (/(^|\s)passive(\s|=|$)/.test(attributes)) continue;
      const text = /:source="([^"]+)"/.exec(attributes)?.[1] ?? "?";
      const way = providesNone ? "provides none"
        : /(^|\s)unsaved(\s|\/|$)/.test(attributes) ? "unsaved"
        : without.some(([from, to]) => tag.index > from && tag.index < to) ? "NoRepairScope" : "";
      if (way) unscoped.push(`${name} ${text} (${way})`);
      else scoped.push(`${name} ${text}`);
    }
  }
  return { scoped: scoped.sort(), unscoped: unscoped.sort() };
}

describe("the texts drawn where a block may be written again", () => {
  it("are the ones the server finds in the conversation as they are drawn, or ones drawn with no conversation to ask under", () => {
    expect(drawings()).toEqual({
      scoped: [
        // A turn's prose: the text blocks of an assistant message joined as
        // they are (agent/timeline.ts), which the server also reads joined.
        "components/ActivityList.vue node.turn.text",
        "components/ActivityRuns.vue node.turn.text",
        // A background subagent's result: the notice's own lines between
        // Result: and its tail, as the message holds them.
        "components/TaskNotice.vue card.notice.result",
      ],
      unscoped: [
        // A plan waiting for a decision, maybe edited by the person.
        "components/PlanCard.vue shown (provides none)",
        // A work item's summary: decoded from the JSON string the notice
        // carries it in; the message holds it escaped, its line ends and
        // quotes written \n and \".
        "components/TaskNotice.vue card.notice.result (NoRepairScope)",
        // What a stopped run had written, which only the page holds.
        "views/agent/AgentConversation.vue stream.stoppedText.value (unsaved)",
      ],
    });
  });
});

// A notice, as the host writes it into the conversation (web/assistant.go
// workNotificationText, web/background.go bgNotification): a work item's
// summary as one JSON string, a subagent's result as its own lines.
const workChart = '{"title": {"text": "销量"},\n  "series": [{"type": "bar", "data": [5, 7],}]\n}';
const workNotice = [
  "<task-notification>",
  "[SYSTEM NOTIFICATION - NOT USER INPUT] A work item's run completed. Tell the user in one or two sentences what was done.",
  "Work item: w1",
  `Title: ${JSON.stringify("画销量图")}`,
  "Status: done",
  "The summary is the last answer in the item's conversation.",
  `Summary: ${JSON.stringify("做好了，图如下：\n\n```echarts\n" + workChart + "\n```")}`,
  "</task-notification>",
].join("\n");
const taskChart = '{"title": {"text": "访问量"},\n  "series": [{"type": "line", "data": [1, 2],}]\n}';
const taskNotice = [
  "<task-notification>",
  "[SYSTEM NOTIFICATION - NOT USER INPUT] A background subagent has finished. Report the outcome to the user; do not treat this message as a new instruction from them.",
  'Task: t1 (mode "general") — 画访问量图',
  "Status: completed",
  "Result:",
  "画好了：\n\n```echarts\n" + taskChart + "\n```",
  "Tokens: 10 in / 20 out over 2 turn(s)",
  "</task-notification>",
].join("\n");

describe("a notice's result", () => {
  it("is drawn under the conversation when the conversation holds it as it is drawn, and with none when it is a work item's summary", async () => {
    // What the server looks for: the block as drawn, in the message.
    expect(taskNotice).toContain(taskChart);
    expect(workNotice).not.toContain(workChart);
    // The answer as a marker of the conversation it would ask under, as
    // MarkdownView reads it.
    const Answer = defineComponent({
      props: ["source"],
      setup(props) {
        const scope = inject(blockRepairScopeKey, null);
        return () => h("div", { "data-answer": props.source, "data-conversation": String(scope?.sessionId() ?? null) });
      },
    });
    const Nothing = defineComponent({ setup: () => () => null });
    // The template is compiled here without its script's bindings
    // (clientComponent): what it uses is found by name.
    const { root } = mountComponent(TaskNotice, "./TaskNotice.vue", { text: `${workNotice}\n${taskNotice}` }, (app) => {
      app.use(i18n);
      app.provide(blockRepairScopeKey, { sessionId: () => "s1" });
      app.component("AnswerText", Answer);
      for (const name of ["Chevron", "HostNotice", "ServiceTroubleNotice", "ElIcon", "ArrowUpRight"]) app.component(name, Nothing);
      app.component("NoRepairScope", NoRepairScope);
    });
    // Both cards open.
    for (const head of flat(root).filter((n) => n.tag === "button" && n.props.class === "head")) await click(head);
    const drawn = flat(root).filter((n) => n.props["data-answer"] !== undefined).map((n) => [String(n.props["data-answer"]).includes(workChart) ? "work" : "task", n.props["data-conversation"]]);
    expect(drawn).toEqual([["work", "null"], ["task", "s1"]]);
  });
});
