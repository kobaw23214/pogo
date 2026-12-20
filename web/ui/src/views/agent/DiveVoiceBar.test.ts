import { ref } from "vue";
import { describe, expect, it, vi } from "vitest";
import { renderBase } from "@/components/base/testing";
import DiveVoiceBar from "./DiveVoiceBar.vue";

const context = vi.hoisted(() => ({ page: {} }));
vi.mock("@/agent/page/context", () => ({ useAgentPageContext: () => context.page }));

function playback(state = "ready", enabled = true, interrupted = false) {
  return {
    playbackState: ref(state), voiceEnabled: ref(enabled), speakingNow: ref(enabled && state === "talking"),
    interrupted: ref(interrupted),
  };
}

describe("Dive conversation rendering", () => {
  it.each(["choose", "paused", "pausing", "releaseFailed"])("requires a scoped button choice while showing %s", async stage => {
    context.page = {
      t: (key: string) => key, busy: ref(false), sending: ref(false),
      computer: { state: ref(null) },
      dive: {
        ...playback(), phase: ref("listening"), target: ref({ name: "Desktop", model: "example" }),
        listening: ref(true), notice: ref(""), lines: ref([]),
        windowChange: ref({ stage, options: ["minimizeFolders", "minimizeAll"] }),
      },
    };
    const { html } = await renderBase(DiveVoiceBar);
    expect(html).toContain("diveWindows." + stage);
    expect(html).toContain('data-testid="dive-window-cancel"');
    for (const option of ["minimizeFolders", "minimizeAll"]) {
      expect(html.includes('data-testid="dive-window-' + option + '"')).toBe(["paused", "choose"].includes(stage));
    }
    expect(html).not.toContain("dive-window-closeAll");
  });

  it("renders one text input and passive Markdown for the assistant in the same panel", async () => {
    context.page = {
      t: (key: string) => key,
      computer: { paused: ref(false), state: ref(null) }, busy: ref(false), sending: ref(false),
      dive: {
        ...playback(),
        phase: ref("listening"), target: ref({ name: "Desktop", model: "example" }),
        listening: ref(true), notice: ref("dive.ended"), lines: ref([
          { role: "user", id: 1, text: "Open a document" },
          { role: "user", id: 2, text: "Change to the next document" },
          { role: "assistant", id: 3, ts: Date.now(), call: { usage: { output: 72 }, ttft_ms: 130, last_content_ms: 1130 }, text: "I found <document>.\n\n- **Chrome**" },
        ]),
      },
    };
    const { html } = await renderBase(DiveVoiceBar);
    expect(html).toContain('role="log"');
    expect(html).toContain("Open a document");
    expect(html).toContain('data-testid="dive-caption">Change to the next document');
    expect(html).toContain('data-testid="dive-reply"');
    expect(html).toContain('I found &lt;document&gt;.');
    expect(html).toContain('<strong>Chrome</strong>');
    expect(html).toContain("72 token/s");
    expect(html).not.toContain("<document>");
    expect(html).toContain('data-testid="dive-instruction"');
    expect(html).toContain('data-testid="dive-send"');
    expect(html).toContain('data-testid="dive-exit"');
    expect(html).toContain('data-testid="dive-screen-preview"');
    expect(html).not.toContain('data-testid="desktop-preview"');
    expect(html).toContain('data-testid="dive-mute"');
    expect(html).toContain('aria-pressed="true" data-testid="dive-voice"');
    expect(html).not.toContain('data-testid="dive-interrupt"');
    expect(html).toContain('data-testid="dive-hint">dive.next');
  });

  it("shows a failed task beside the matching utterance without a second generic failure hint", async () => {
    context.page = {
      t: (key: string) => key, busy: ref(false), sending: ref(false),
      lastRunOutcome: ref({ kind: "failed", detail: "provider SECRET" }),
      computer: { state: ref(null), canPause: ref(false) },
      dive: {
        ...playback(), phase: ref("listening"), target: ref({ name: "Desktop", model: "example" }),
        listening: ref(true), notice: ref("dive.ended"),
        lines: ref([{ role: "user", id: 1, text: "Open settings" },
          { role: "assistant", id: 2, failed: true, text: "Shortcut unavailable." }]),
      },
    };
    const { html } = await renderBase(DiveVoiceBar);
    expect(html).toContain('data-testid="dive-failure">runNotice.failedTitle');
    expect(html).toContain("Shortcut unavailable.");
    expect(html).not.toContain("dive.failed");
    expect(html).not.toContain("provider SECRET");
  });

  it.each([
    ["talking", true, true, false, "dive.talkingLive"],
    ["talking", true, false, false, "dive.talking"],
    ["ready", false, true, false, "dive.voiceOff"],
    ["ready", true, true, true, "dive.interrupted"],
    ["loading", true, true, false, "dive.voiceLoading"],
    ["unavailable", true, true, false, "dive.voiceUnavailable"],
    ["error", true, true, false, "dive.voiceError"],
  ] as const)("shows %s output independently of voice enabled %s and microphone %s", async (state, enabled, listening, interrupted, label) => {
    context.page = {
      t: (key: string) => key, busy: ref(false), sending: ref(false),
      computer: { state: ref(null), canPause: ref(false) },
      dive: {
        ...playback(state, enabled, interrupted),
        phase: ref(listening ? "listening" : "muted"), target: ref({ name: "Desktop", model: "example" }),
        listening: ref(listening), notice: ref(interrupted ? "dive.interrupted" : "dive.ended"),
        lines: ref([{ role: "assistant", id: 1, text: "Done." }]),
      },
    };
    const { html, body } = await renderBase(DiveVoiceBar);
    expect(body).toBe("");
    expect(html).toContain(`data-testid="dive-playback">${label}`);
    expect(html).toContain(`aria-pressed="${enabled}" data-testid="dive-voice"`);
    expect(html).toContain(`aria-pressed="${!listening}" data-testid="dive-mute"`);
    expect(html).toContain('data-testid="dive-instruction"');
    expect(html).toContain('data-testid="dive-reply"');
    expect(html).toContain('<p>Done.</p>');
    expect(html.includes('data-testid="dive-interrupt"')).toBe(state === "talking");
    if (interrupted) expect(html.match(/dive\.interrupted/g)).toHaveLength(1);
    expect(html).not.toContain("dive.interruptPause");
    if (!listening || state === "talking") expect(html).not.toContain("dive.next");
  });

  it.each(["pending", "active", "paused", "stopping"])("keeps %s controls and transcript inside the same panel", async state => {
    context.page = {
      t: (key: string) => key, busy: ref(true), sending: ref(false),
      computer: {
        state: ref(state), paused: ref(state === "paused"), progress: ref({ revision: 1 }),
        choice: ref({ control: true, device: "pc", name: "Desk", fingerprint: "abcdef", realtime: true }),
        awaiting: ref(null), canPause: ref(state === "active"), canEdit: ref(true),
      },
      dive: {
        ...playback("talking"),
        phase: ref("listening"), target: ref({ name: "Desk", model: "vision" }), listening: ref(true),
        notice: ref("dive.sent"), lines: ref([{ role: "user", id: 1, text: "Open a browser" }]),
      },
    };
    const { html, body } = await renderBase(DiveVoiceBar);
    expect(body).toBe("");
    expect(html.match(/data-testid="dive-bar"/g)).toHaveLength(1);
    expect(html.match(/data-testid="dive-dialogue"/g)).toHaveLength(1);
    expect(html).toContain("Open a browser");
    expect(html).toContain('data-testid="computer-stop"');
    expect(html).toContain('data-testid="dive-mute"');
    expect(html).toContain('data-testid="dive-interrupt"');
    expect(html).not.toContain("dive.interruptPause");
    expect(html.includes('data-testid="dive-instruction"')).toBe(state !== "stopping");
    if (state !== "stopping") expect(html).toContain('placeholder="dive.talk"');
    expect(html).not.toContain("computer.toBottom");
    expect(html).not.toContain("dive.sent");
    if (state === "paused") expect(html).toContain("computer-resume");
    if (state === "active") expect(html).toContain("computer-pause");
  });
});

it.each(["dive.components", "dive.model"])("offers the appropriate recovery for %s", async key => {
  context.page = {
    t: (name: string) => name, busy: ref(false), sending: ref(false),
    computer: { state: ref(null), canPause: ref(false) },
    dive: {
      ...playback(), phase: ref("error"), target: ref({ name: "Desktop", model: "example" }),
      listening: ref(false), notice: ref(""), lines: ref([]), sessionError: ref(key),
    },
  };
  const { html } = await renderBase(DiveVoiceBar);
  expect(html).toContain(key);
  expect(html).toContain('data-testid="dive-exit"');
  expect(html.includes('data-testid="dive-refresh"')).toBe(key === "dive.components");
  expect(html.includes("dive.retry")).toBe(key === "dive.model");
});

it("makes local listening visible in standby and offers explicit resume and exit", async () => {
  context.page = {
    t: (key: string) => key,
    computer: { paused: ref(false), state: ref(null) }, busy: ref(false), sending: ref(false),
    dive: {
      ...playback(), standby: ref(true), phase: ref("listening"), target: ref({ name: "Desktop", model: "example" }),
      listening: ref(false), notice: ref(""), lines: ref([]),
    },
  };
  const { html } = await renderBase(DiveVoiceBar);
  expect(html).toContain("dive.standbyGuide");
  expect(html).not.toContain("dive.listening");
  for (const id of ["dive-exit", "dive-mute", "dive-wake"]) expect(html).toContain('data-testid="' + id + '"');
  expect(html).not.toContain("dive-instruction");
});
