import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, effectScope, h, type Ref } from "vue";
import { renderToString } from "vue/server-renderer";
import type { EventBinding, EventGrant, EventHistory } from "@/api/mcpEvents";
import messages from "@/i18n/messages/mcpEvents";
import WorkflowEventBindings from "./WorkflowEventBindings.vue";

const api = vi.hoisted(() => ({
  target: vi.fn(), types: vi.fn(), save: vi.fn(), control: vi.fn(), list: vi.fn(),
  sources: vi.fn(), history: vi.fn(), skip: vi.fn(),
}));
vi.mock("@/api/mcpEvents", async original => ({
  ...await original<typeof import("@/api/mcpEvents")>(), mcpEvents: api,
}));
vi.mock("vue", async original => ({
  ...await original<typeof import("vue")>(),
  onMounted: () => {}, onBeforeUnmount: () => {}, useSSRContext: () => ({ modules: new Set() }),
}));
vi.mock("vue-i18n", async original => ({
  ...await original<typeof import("vue-i18n")>(),
  useI18n: () => ({ t: (key: string) => key, te: () => true, locale: { value: "zh-CN" } }),
}));

const row: EventBinding = {
  id: "sub", grant_id: "g", arguments: {}, arguments_text: "{}", event_name: "issue",
  state: "paused_version", revision: 4, enabled: false, version_id: "v1", mapping: { topic: "/data/name" },
};
interface Inspector {
  edit(row?: EventBinding, resume?: boolean): Promise<void>;
  save(): Promise<void>;
  action(cb: () => Promise<void>): Promise<void>;
  error: Ref<string>;
  editing: Ref<boolean>;
  skipBlocked(row: EventBinding): Promise<void>;
  skipReason: Ref<string>;
  rows: Ref<EventBinding[]>;
  ready: Ref<boolean>;
  selected: Ref<string>;
  history: Ref<EventHistory[]>;
  sources: Ref<EventGrant[]>;
}
const props = { agentId: "a", workflowId: "w", published: true };
const scopes: ReturnType<typeof effectScope>[] = [];
function setup() {
  const scope = effectScope();
  scopes.push(scope);
  return scope.run(() => (WorkflowEventBindings as unknown as {
    setup(input: typeof props, ctx: unknown): Inspector;
  }).setup(props, { expose() {}, emit() {} }))!;
}
beforeEach(() => {
  vi.resetAllMocks();
  api.target.mockResolvedValue({ version_id: "v2", start_mode: "dataflow", inputs: [{ key: "topic", type: "text" }] });
  api.types.mockResolvedValue({ types: [{ name: "issue", delivery: ["push"] }] });
  api.sources.mockResolvedValue({ sources: [], enabled: true });
  api.list.mockResolvedValue({ subscriptions: [] });
  api.history.mockResolvedValue({ history: [] });
});
afterEach(() => {
  for (const scope of scopes.splice(0)) scope.stop();
});

describe("workflow event controls", () => {
  it("rejects a manual enabled version even when the current draft is dataflow", async () => {
    api.target.mockResolvedValue({version_id:'v-manual', start_mode:'manual', inputs:[]});
    const vm = setup();
    await vm.action(() => vm.edit());
    expect(vm.editing.value).toBe(false);
    expect(vm.error.value).toBe("mcpEvents.errors.version");
    expect(api.types).not.toHaveBeenCalled();
    expect(api.save).not.toHaveBeenCalled();
  });

  it("rebinds to the enabled version and resumes using the revision returned by save", async () => {
    const vm = setup();
    api.save.mockResolvedValue({ ...row, revision: 5, version_id: "v2" });
    api.control.mockResolvedValue({ ...row, revision: 6 });
    await vm.edit(row, true);
    await vm.save();
    expect(api.save).toHaveBeenCalledWith("sub", expect.objectContaining({
      version_id: "v2", expected_revision: 4, mapping: row.mapping,
    }));
    expect(api.control).toHaveBeenCalledWith(expect.objectContaining({ revision: 5 }), "resume");
  });

  it("keeps the form open and puts localized schema feedback beside the submit button", async () => {
    const vm = setup();
    api.save.mockRejectedValue(Object.assign(new Error("subscription arguments do not match the source schema"), {
      code: "mcp_event_arguments",
    }));
    await vm.edit(row);
    await vm.action(() => vm.save());
    expect(vm.editing.value).toBe(true);
    expect(vm.error.value).toBe("mcpEvents.errors.arguments");
    const html = await renderToString(createSSRApp({
      render: () => h({ ...WorkflowEventBindings, setup: () => vm } as Parameters<typeof h>[0], props),
    }));
    expect(html).toMatch(/<form[^>]*>[\s\S]*role="alert"[^>]*>mcpEvents.errors.arguments<\/p>[\s\S]*<button type="submit"[^>]*>mcpEvents.save<\/button>/);
    expect(html).not.toContain("subscription arguments do not match");
  });

  it("sends the displayed blocker and the operator reason even for an empty opaque event ID", async () => {
    const vm = setup();
    const blocker = { ...row, state: "blocked_mapping", blocked_event_id: "" };
    vm.skipReason.value = "source confirmed malformed";
    await vm.skipBlocked(blocker);
    expect(api.skip).toHaveBeenCalledWith(
      expect.objectContaining({ id: "sub", revision: 4 }), "", "source confirmed malformed",
    );
  });

  it("translates recovery reasons in every shipped locale", () => {
    const expected = [
      "remote_termination", "source_unavailable", "local_queue_high_water", "owner_changed",
      "source_or_identity_changed", "target_unavailable", "source_or_owner_changed", "forbidden",
      "invalid_arguments", "remote_quota", "header_mismatch", "recheck_descriptor", "unauthorized",
      "push_unsupported", "invalid_protocol_frame", "arguments_changed", "event_removed", "local_source_rate",
      "maintenance", "agent_changed", "version_changed", "workflow_version_changed", "reader_capacity",
      "upstream_unavailable", "upstream_internal_error", "upstream_server_error", "upstream_not_found",
      "unexpected_content_type", "source_disabled", "source_enabled", "source_invalidated", "reauthorized", "skipped",
      "local_store_failed", "local_prepare_failed", "local_admit_failed", "blocked_event", "resources_unavailable",
    ];
    for (const [locale, labels] of Object.entries(messages.messages)) {
      expect(expected.filter(key => !Object.prototype.hasOwnProperty.call(labels.states, key)), locale).toEqual([]);
      expect(labels.detail, locale).toContain("{text}");
    }
  });

  it("offers a stopped binding on an earlier version the rebind, not a resume that would be refused", async () => {
    // Enabling a version moves only listening bindings to "needs review"; one
    // that was already paused keeps its state and still names the old version.
    const published = { ...props, publishedVersion: "v2" };
    const render = async (binding: EventBinding) => {
      const scope = effectScope();
      scopes.push(scope);
      const vm = scope.run(() => (WorkflowEventBindings as unknown as {
        setup(input: typeof published, ctx: unknown): Inspector & { enabled: Ref<boolean>; publishedMode: Ref<string | undefined> };
      }).setup(published, { expose() {}, emit() {} }))!;
      vm.rows.value = [binding];
      vm.ready.value = true;
      vm.enabled.value = true;
      vm.publishedMode.value = "dataflow";
      return (await renderToString(createSSRApp({
        render: () => h({ ...WorkflowEventBindings, setup: () => vm } as Parameters<typeof h>[0], published),
      }))).replace(/<!--[\s\S]*?-->/g, "");
    };
    const paused: EventBinding = { ...row, state: "paused", enabled: false, version_id: "v1" };
    const stale = await render(paused);
    expect(stale).toContain("mcpEvents.rebind");
    expect(stale).toContain('data-testid="event-binding-stale-version"');
    expect(stale).not.toContain("mcpEvents.states.resume");
    const current = await render({ ...paused, version_id: "v2" });
    expect(current).toContain("mcpEvents.states.resume");
    expect(current).not.toContain("mcpEvents.rebind");
    expect(current).not.toContain("event-binding-stale-version");
    // A blocked occurrence on the earlier version is rebound, not skipped.
    const blocked = await render({ ...paused, state: "blocked_mapping", blocked_event_id: "e1" });
    expect(blocked).toContain("mcpEvents.rebind");
    expect(blocked).not.toContain("mcpEvents.skip");
  });

  it("says what failed on the card and in the history, and does not call a local failure a mapping problem", async () => {
    const vm = setup();
    const paused: EventBinding = {
      ...row, state: "blocked_mapping", last_reason: "local_prepare_failed", blocked_event_id: "e1",
      last_detail: "节点 s1 绑定的技能已撤销或不存在",
    };
    vm.rows.value = [paused, { ...row, id: "other", state: "blocked_mapping", last_reason: "payload_schema" }];
    vm.ready.value = true;
    vm.selected.value = "sub";
    vm.history.value = [
      { id: 2, at: 2, kind: "blocked_mapping", reason: "local_prepare_failed", event_id: "e1", detail: "节点 s1 绑定的技能已撤销或不存在" },
      { id: 1, at: 1, kind: "reconnecting", reason: "local_prepare_failed", attempts: 4, first_at: 1, last_at: 1, detail: "节点 s1 绑定的技能已撤销或不存在" },
    ];
    const html = (await renderToString(createSSRApp({
      render: () => h({ ...WorkflowEventBindings, setup: () => vm } as Parameters<typeof h>[0], props),
    }))).replace(/<!--[\s\S]*?-->/g, "");
    // The card of the paused binding, then the other binding's card, then the history.
    expect(html).toMatch(/mcpEvents.states.blocked_event · mcpEvents.states.local_prepare_failed[\s\S]*class="detail"[^>]*>mcpEvents.detail<\/p>/);
    expect(html).toMatch(/mcpEvents.states.blocked_mapping · mcpEvents.states.payload_schema/);
    expect(html.match(/<span class="detail"[^>]*>mcpEvents.detail<\/span>/g)).toHaveLength(2);
  });

  it("lists a source by its name and marks only one that uses an account's own credentials", async () => {
    const vm = setup();
    vm.sources.value = [
      { id: "g1", username: "", source_name: "expand-mcp", identity_mode: "operator" },
      { id: "g2", username: "", source_name: "expand-mcp", identity_mode: "account" },
    ];
    await vm.edit();
    const html = (await renderToString(createSSRApp({
      render: () => h({ ...WorkflowEventBindings, setup: () => vm } as Parameters<typeof h>[0], props),
    }))).replace(/<!--[\s\S]*?-->/g, "");
    expect(html).toMatch(/<option value="g1"[^>]*>\s*expand-mcp\s*<\/option>/);
    expect(html).toMatch(/<option value="g2"[^>]*>\s*expand-mcp · mcpEvents.personal\s*<\/option>/);
    expect(html).not.toContain("mcpEvents.operator");
  });
});
