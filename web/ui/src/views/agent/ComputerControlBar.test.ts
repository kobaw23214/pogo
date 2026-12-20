import { describe, expect, it, vi } from "vitest";
import { ref } from "vue";
import { renderBase } from "@/components/base/testing";
import ComputerControlBar from "./ComputerControlBar.vue";

const context = vi.hoisted(() => ({ page: {} }));
vi.mock("@/agent/page/context", () => ({ useAgentPageContext: () => context.page }));

async function render(state: string, revision?: number, last_action?: string, apps?: string[], active_app?: string) {
  context.page = { t: (key: string) => key, computer: {
    choice: ref({ name: "Test PC", fingerprint: "abcd1234567890", apps }), state: ref(state),
    progress: ref({ revision, last_action, realtime: apps ? { active_app, latest: 2 } : undefined }), awaiting: ref(null), canPause: ref(state === "active"),
    paused: ref(state === "paused"), canEdit: ref(["active", "connecting", "paused"].includes(state)),
  } };
  return (await renderBase(ComputerControlBar)).body;
}

async function renderExecution(fields: Record<string, unknown> = {}, state = "active", last = "verified", reason?: string) {
  context.page = { t: (key: string, args?: { ms?: number }) => [key, args?.ms].join(" "), computer: {
    choice: ref({ name: "PC", fingerprint: "abcd", realtime: true, control: true, model: "fast" }),
    state: ref(state), progress: ref({ state, last_action: last, reason, realtime: {
      phase: "observe", latest: 7, reporting: true, execution_ms: 5378, ...fields,
    } }), awaiting: ref(null), canPause: ref(false), paused: ref(false), canEdit: ref(false),
  } };
  return (await renderBase(ComputerControlBar)).body;
}

describe("floating computer controls", () => {
  it("keeps Stop but removes both resume and edit while a replacement is pending", async () => {
    await render("paused", 1);
    const { html } = await renderBase(ComputerControlBar, { inline: true, holdForChoice: true });
    expect(html).toContain('data-testid="computer-stop"');
    expect(html).not.toMatch(/computer-resume|computer-edit/);
  });
  it("keeps the device name and Stop visible outside the composer while the task runs", async () => {
    for (const state of ["pending", "connecting", "active", "pausing", "paused", "resuming", "stopping", "unconfirmed"]) {
      const html = await render(state, 1);
      expect(html).toContain("Test PC · ABCD12345678");
      expect(html).toContain("computer." + state);
      expect(html).toContain('data-testid="computer-stop"');
      expect(html).toContain('data-testid="computer-emergency-stop"');
      expect(html).toContain("computer.emergencyStop");
      expect(html).toContain("computer.stopGuide");
      expect(html).not.toContain('data-testid="computer-instruction"');
    }
  });
  it("displays only selected apps and highlights the foreground app reported by the host", async () => {
    expect(await render("active", 1)).not.toContain('data-testid="computer-apps"');
    const apps = ["Source", "Target"];
    const html = await render("active", 2, "verified", apps, "Target");
    expect(html).toContain('data-testid="computer-apps"');
    expect(html).toContain("Source");
    expect(html).toMatch(/aria-current="true">\s*Target/);
    expect(html).toContain("computer.foreground");
    const mismatch = await render("active", 3, "verified", apps, "Unselected");
    expect(mismatch).not.toContain("Unselected");
    expect(mismatch).not.toContain("computer.foreground");
  });

  it("shows the active receiver, samples and mean decision duration without exposing raw frames", async () => {
    context.page = { t: (key: string, args?: { ms?: number; n?: number }) => [key, args?.ms ?? args?.n].join(" "), computer: {
      choice: ref({ name: "PC", fingerprint: "abcd", model: "chat", vision_model: "fast", realtime: true, continuous: true }),
      state: ref("active"), progress: ref({ revision: 1, realtime: {
        latest: 7, samples: 4, vision_model: "fast", decisions: 3, decision_ms: 1508,
      } }), awaiting: ref(null), canPause: ref(true), paused: ref(false), canEdit: ref(true),
    } };
    const html = (await renderBase(ComputerControlBar)).body;
    expect(html).toContain("fast");
    expect(html).not.toContain("chat");
    expect(html).toContain("computer.samples 4");
    expect(html).toContain("computer.averageMs 503");
    expect(html).not.toContain("computer.continuous");
    expect(html).not.toContain("computer-active-fusion");
  });
  it("keeps internal capture capabilities out of the live summary during handoff and execution", async () => {
    for (const pending of [true, false]) {
      context.page = { t: (key: string) => key, computer: {
        choice: ref({ name: "PC", fingerprint: "abcd", realtime: true, desktop_fusion: pending }),
        state: ref(pending ? "connecting" : "active"),
        progress: ref(pending ? undefined : { realtime: { desktop_fusion: true, latest: 3 } }),
        awaiting: ref(null), canPause: ref(false), paused: ref(false), canEdit: ref(false),
      } };
      const html = (await renderBase(ComputerControlBar)).body;
      expect(html).not.toContain("computer-active-fusion");
      expect(html).not.toContain("computer.desktopFusion");
    }
  });

  it("keeps the overview visible without showing a conflicting window-only tooltip", async () => {
    for (const pending of [true, false]) {
      context.page = { t: (key: string, args?: { model?: string }) => [key, args?.model].join(" "), computer: {
        choice: ref({ name: "PC", fingerprint: "abcd", realtime: true, model: "fast",
          desktop_fusion: true, desktop_overview: pending }),
        state: ref(pending ? "connecting" : "active"),
        progress: ref(pending ? undefined : { realtime: { desktop_fusion: true, desktop_overview: true, latest: 3 } }),
        awaiting: ref(null), canPause: ref(false), paused: ref(false), canEdit: ref(false),
      } };
      const html = (await renderBase(ComputerControlBar)).body;
      expect(html).toContain("computer-active-overview");
      expect(html).toContain("computer.desktopOverviewScope fast");
      expect(html).not.toContain("computer.desktopFusionScope");
    }
  });
  it("shows verified sequence time through read-only review and reply without claiming task success", async () => {
    for (const phase of ["observe", "decide", "review"]) {
      const html = await renderExecution({ phase });
      expect(html).toContain("computer.executionMs 5378");
      expect(html).toContain(phase === "observe" ? "computer.checkingView" : "computer.preparingReply");
      expect(html).toContain('data-testid="computer-stop"');
      expect(html).not.toContain("computer.ended");
      expect(html).not.toContain("computer.active");
    }
  });
  it("never infers completion on a stale receipt, interrupted task or malformed progress", async () => {
    const cases = [
      ...[0, -6, NaN, Infinity, "100", 1.05, undefined].map(execution_ms => renderExecution({ execution_ms })),
      ...["act", "report", "ended"].map(phase => renderExecution({ phase })),
      ...["stopping", "unconfirmed", "connecting", "paused"].map(state => renderExecution({}, state)),
      ...["unknown", "dispatched", "not_executed", ""].map(last => renderExecution({}, "active", last)),
      renderExecution({ reporting: false }), renderExecution({ reporting: undefined }),
      renderExecution({}, "active", "verified", "USER_TAKEOVER"),
      renderExecution({}, "active", "verified", "CONTROL_UNCONFIRMED"),
    ];
    for (const html of await Promise.all(cases)) {
      expect(html).not.toContain("computer-execution-ms");
      expect(html).not.toContain("computer-reporting");
      expect(html).toContain('data-testid="computer-stop"');
    }
  });
  it("hides revision-sensitive controls on older servers and distinguishes resume from pause", async () => {
    expect(await render("active")).not.toContain("computer-edit");
    expect(await render("active", 1)).toContain("computer-pause");
    const paused = await render("paused", 2, "verified");
    expect(paused).toContain("computer.verified");
    expect(paused).toContain("computer-resume");
    expect(paused).not.toContain('data-testid="computer-pause"');
    const uncertain = await render("paused", 3, "unknown");
    expect(uncertain).toContain("computer.uncertain");
    expect(uncertain).toMatch(/<button [^>]*disabled[^>]*computer-resume/);
  });
});
