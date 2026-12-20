import { afterEach, describe, expect, it } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import type { AgentEvent, CompactRun } from "@/api/types";
import CompactionCard from "@/components/CompactionCard.vue";
import { useAgentStream } from "./useAgentStream";

const run: CompactRun = { auto: true, started_at: 1000, before_tokens: 6000, prompt_tokens: 18_033, threshold: 18_000 };
const event = (type: AgentEvent["type"], seq: number, extra: Partial<AgentEvent> = {}) => ({ type, seq, ts: seq, ...extra }) as AgentEvent;

describe("a compaction as it runs", () => {
  const streams: ReturnType<typeof useAgentStream>[] = [];
  afterEach(() => { for (const stream of streams.splice(0)) stream.disconnect(); });
  const open = () => { const stream = useAgentStream(); streams.push(stream); return stream; };

  it("is known from compact_start to compact_end, whichever way it ends", () => {
    const stream = open();
    expect(stream.compactRun.value).toBeNull();
    stream.apply(event("compact_start", 1, { compact: run }));
    expect(stream.compactRun.value).toEqual(run);
    stream.apply(event("compact_end", 2, { compact: { ...run, finished_at: 4000, ok: true, after_tokens: 900 } }));
    expect(stream.compactRun.value).toBeNull();
    // A failure ends it just the same.
    stream.apply(event("compact_start", 3, { compact: { ...run, started_at: 5000 } }));
    stream.apply(event("compact_end", 4, { compact: { ...run, started_at: 5000, finished_at: 6000, reason: "timeout" } }));
    expect(stream.compactRun.value).toBeNull();
  });

  it("is in the snapshot for a page opened half way, and gone from one taken after", () => {
    const stream = open();
    const snapshot = { messages: [], results: {}, live: { pending_tools: [], pending_gates: [], pending_user_inputs: [] }, run: { active: false }, policy: { mode: "standard" } };
    stream.apply(event("snapshot", 1, { snapshot: { ...snapshot, compacting: run } } as never));
    expect(stream.compactRun.value).toEqual(run);
    stream.apply(event("snapshot", 2, { snapshot } as never));
    expect(stream.compactRun.value).toBeNull();
  });
});

describe("the card while a compaction runs", () => {
  const render = (props: Record<string, unknown>) => { setLocale("zh-CN"); return renderToString(createSSRApp({ render: () => h(CompactionCard, { state: "running", startedAt: Date.now(), ...props }) }).use(i18n)); };

  it("says the conversation is being tidied when the threshold started it", async () => {
    const html = await render({ auto: true });
    expect(html).toContain("正在整理前面的对话");
    expect(html).toContain("对话变长了，整理好就接着做");
    expect(html).not.toContain("正在压缩上下文");
  });

  it("keeps its own words when a person asked for it", async () => {
    const html = await render({});
    expect(html).toContain("正在压缩上下文");
  });
});

describe("a confirmation card as it arrives", () => {
  it("keeps the rules it may offer and what the command sends out", () => {
    const stream = useAgentStream();
    try {
      const options = [{ kind: "exact" as const, command: "go test ./...", label: "go test ./..." }, { kind: "prefix" as const, prefix: ["go", "test"], label: "go test" }];
      stream.apply(event("gate_request", 1, { gate_id: "g1", call_id: "c1", name: "bash", args: { command: "go test ./..." }, deadline: 9, rule_options: options, outbound: ["git push"] } as never));
      expect(stream.live.value.pending_gates[0]).toMatchObject({ gate_id: "g1", rule_options: options, outbound: ["git push"] });
      stream.apply(event("gate_request", 2, { gate_id: "g2", call_id: "c2", name: "bash", args: { command: "ls" }, deadline: 9 } as never));
      expect(stream.live.value.pending_gates[1]).not.toHaveProperty("rule_options");
      expect(stream.live.value.pending_gates[1]).not.toHaveProperty("deny_options");
      expect(stream.live.value.pending_gates[1]).not.toHaveProperty("ask_rule");
    } finally { stream.disconnect(); }
  });

  it("keeps the 总是拒绝 rules it may offer, and the 总是先问 rule that raised it", () => {
    const stream = useAgentStream();
    try {
      const denies = [{ kind: "exact" as const, command: "npm publish", effect: "deny" as const, label: "npm publish" }, { kind: "prefix" as const, prefix: ["npm", "publish"], effect: "deny" as const, label: "npm publish" }];
      stream.apply(event("gate_request", 1, { gate_id: "g1", call_id: "c1", name: "bash", args: { command: "npm publish" }, deadline: 0, deny_options: denies, ask_rule: "npm publish" } as never));
      expect(stream.live.value.pending_gates[0]).toMatchObject({ deny_options: denies, ask_rule: "npm publish" });
    } finally { stream.disconnect(); }
  });

  it("says a deny rule was not saved as a notice of its own, not as a failed turn", () => {
    const stream = useAgentStream();
    try {
      const live = { sessionId: "s1", replay: false };
      stream.apply(event("error", 1, { error: "the deny rule was not saved (the rule does not cover the call it was saved from); the call was refused this once" } as never), live);
      expect(stream.ruleNotSaved.value).toMatchObject({ reason: "the rule does not cover the call it was saved from", deny: true });
      expect(stream.streamError.value).toBeFalsy();
      stream.apply(event("error", 2, { error: "the rule was not saved (at most 200 rules per Agent); this command will not be asked about again in this conversation" } as never), live);
      expect(stream.ruleNotSaved.value).toMatchObject({ reason: "at most 200 rules per Agent" });
      expect(stream.ruleNotSaved.value).not.toHaveProperty("deny");
    } finally { stream.disconnect(); }
  });

  it("says a rule was saved, and that one was not, only for what happens while the page watches", () => {
    const stream = useAgentStream();
    try {
      // apply() without a delivery is a replay: history, not news.
      stream.apply(event("policy_changed", 1, { policy: { mode: "standard" }, saved_rule: { id: "r1", kind: "prefix", prefix: ["go", "test"], created_at: 1 } } as never));
      expect(stream.savedRule.value).toBeNull();
      stream.apply(event("error", 2, { error: "the rule was not saved (this prefix would allow running anything and cannot be saved); this command will not be asked about again in this conversation" } as never));
      expect(stream.ruleNotSaved.value).toBeNull();
      // And it is never a failed turn.
      expect(stream.streamError.value).toBeFalsy();
      stream.apply(event("error", 3, { error: "model exploded" } as never));
      expect(stream.streamError.value).toBe("model exploded");
    } finally { stream.disconnect(); }
  });
});

describe("a review of the changes, asked for by hand", () => {
  it("comes from the snapshot and from code_review, whatever its state", () => {
    const stream = useAgentStream();
    try {
      const snapshot = { messages: [], results: {}, live: { pending_tools: [], pending_gates: [], pending_user_inputs: [] }, run: { active: false }, policy: { mode: "standard" } };
      const review = { id: "cr1", state: "done", requested_at: 1, files: 1, findings: [{ id: "f1", file: "a.py", line: 2, severity: "high", title: "x" }] };
      stream.apply(event("snapshot", 1, { snapshot: { ...snapshot, code_review: review } } as never));
      expect(stream.codeReview.value).toMatchObject({ id: "cr1", state: "done" });
      stream.apply(event("code_review", 2, { code_review: { ...review, id: "cr2", state: "running", findings: undefined } } as never));
      expect(stream.codeReview.value).toMatchObject({ id: "cr2", state: "running" });
      // A run starting does not take it away.
      stream.apply(event("run_start", 3, { run_id: "r1" } as never));
      expect(stream.codeReview.value?.id).toBe("cr2");
      stream.apply(event("snapshot", 4, { snapshot } as never));
      expect(stream.codeReview.value).toBeNull();
    } finally { stream.disconnect(); }
  });
});

describe("images the model is no longer sent", () => {
  it("are collected from each event and restored from a snapshot", () => {
    const stream = useAgentStream();
    try {
      stream.apply(event("images_retired", 1, { images_retired: { images: [{ ref: "uploads/a.png" }, { ref: "uploads/shot.jpg", call_id: "c1" }], reason: "count", sent: 10, retired_total: 2 } } as never));
      stream.apply(event("images_retired", 2, { images_retired: { images: [{ ref: "uploads/b.png" }], reason: "bytes" } } as never));
      expect([...stream.retiredImages.value]).toEqual(["uploads/a.png", "uploads/shot.jpg", "uploads/b.png"]);
      // A rewind's snapshot starts the list over.
      const snapshot = { messages: [], results: {}, live: { pending_tools: [], pending_gates: [], pending_user_inputs: [] }, run: { active: false }, policy: { mode: "standard" } };
      stream.apply(event("snapshot", 3, { snapshot: { ...snapshot, retired_images: ["uploads/a.png"] } } as never));
      expect([...stream.retiredImages.value]).toEqual(["uploads/a.png"]);
    } finally { stream.disconnect(); }
  });
});

describe("an answer the person stopped", () => {
  const open = () => useAgentStream();

  it("keeps what was written when the run ends before the reply settled", () => {
    const stream = open();
    try {
      stream.apply(event("run_start", 1, { run_id: "r1" } as never));
      stream.apply(event("token", 2, { text: "下面一共 8 节，" } as never));
      stream.apply(event("token", 3, { text: "每节两段。" } as never));
      stream.apply(event("run_end", 4, { end_reason: "aborted" } as never));
      expect(stream.stoppedText.value).toBe("下面一共 8 节，每节两段。");
      // The next run starts clean.
      stream.apply(event("run_start", 5, { run_id: "r2" } as never));
      expect(stream.stoppedText.value).toBe("");
    } finally { stream.disconnect(); }
  });

  it("keeps it when the stopped reply was recorded without its text", () => {
    const stream = open();
    try {
      stream.apply(event("run_start", 1, { run_id: "r1" } as never));
      stream.apply(event("token", 2, { text: "写到一半" } as never));
      stream.apply(event("message", 3, { message_id: "m1", role: "assistant", content: [{ type: "thinking", thinking: "…" }] } as never));
      stream.apply(event("run_end", 4, { end_reason: "aborted" } as never));
      expect(stream.stoppedText.value).toBe("写到一半");
    } finally { stream.disconnect(); }
  });

  it("keeps nothing for a run that finished, that the server stopped, or whose reply is in the transcript", () => {
    const stream = open();
    try {
      stream.apply(event("run_start", 1, { run_id: "r1" } as never));
      stream.apply(event("token", 2, { text: "完整的回答" } as never));
      stream.apply(event("message", 3, { message_id: "m1", role: "assistant", content: [{ type: "text", text: "完整的回答" }] } as never));
      stream.apply(event("run_end", 4, { end_reason: "end_turn" } as never));
      expect(stream.stoppedText.value).toBe("");
      stream.apply(event("run_start", 5, { run_id: "r2" } as never));
      stream.apply(event("token", 6, { text: "写到一半" } as never));
      stream.apply(event("run_end", 7, { end_reason: "aborted", abort_reason: "idle" } as never));
      expect(stream.stoppedText.value).toBe("");
      // Stopped after a reply settled with its text: the transcript has it.
      stream.apply(event("run_start", 8, { run_id: "r3" } as never));
      stream.apply(event("token", 9, { text: "已经记下" } as never));
      stream.apply(event("message", 10, { message_id: "m2", role: "assistant", content: [{ type: "text", text: "已经记下" }] } as never));
      stream.apply(event("run_end", 11, { end_reason: "aborted" } as never));
      expect(stream.stoppedText.value).toBe("");
    } finally { stream.disconnect(); }
  });
});
