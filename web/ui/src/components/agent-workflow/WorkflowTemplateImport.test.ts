import { afterEach, describe, expect, it, vi } from "vitest";
import { defineComponent, h, reactive } from "vue";
import { gt } from "@/i18n";
import type { AgentWorkflowTemplate } from "@/api/agentWorkflows";
import { click, deferred, find, flat, flush, mountComponent, text } from "../websiteComponentTestHarness";
import WorkflowTemplateImport from "./WorkflowTemplateImport.vue";

vi.mock("vue-i18n", async original => ({ ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: gt }) }));

const fixture: AgentWorkflowTemplate = {
  format: "pogo.workflow-template",
  version: 1,
  workflow: {
    name: "整理资料",
    steps: [{
      kind: "code",
      id: "read",
      code: {
        language: "python",
        source: "return { 'read': inputs['count'] }",
        inputs: { count: { type: "integer", value: "test-precise-number" } },
        outputs: { read: { type: "integer" } },
      },
    }],
    start_mode: "dataflow",
    tool_approval_mode: "strict",
  },
};
const fixtureJson = JSON.stringify(fixture, null, 2).replace('"test-precise-number"', "9007199254740993");

const cleanups: (() => void)[] = [];
afterEach(() => { for (const cleanup of cleanups.splice(0)) cleanup(); });

function mount() {
  const imported = vi.fn();
  const props = reactive({
    modelValue: true,
    busy: false,
    error: "",
    "onUpdate:modelValue": (value: boolean) => { props.modelValue = value; },
    onImport: imported,
  });
  const dialog = defineComponent({
    props: ["modelValue"],
    setup: (state, { slots }) => () => state.modelValue ? h("section", [slots.default?.(), slots.footer?.()]) : null,
  });
  const button = defineComponent({
    props: ["disabled", "loading"],
    setup: (state, { slots }) => () => h("button", { disabled: state.disabled || state.loading }, slots.default?.()),
  });
  const { app, root } = mountComponent(WorkflowTemplateImport, "./agent-workflow/WorkflowTemplateImport.vue", props, app => {
    app.component("el-dialog", dialog);
    app.component("PgButton", button);
  });
  cleanups.push(() => app.unmount());
  const nodes = (id: string) => flat(root).filter(node => node.props["data-testid"] === id);
  const confirm = () => find(root, node => node.props["data-testid"] === "workflow-template-confirm");
  const choose = (file: File) => {
    const input = find(root, node => node.props["data-testid"] === "workflow-template-file");
    return (input.props.onChange as (event: { target: { files: File[]; value: string } }) => Promise<void>)({ target: { files: [file], value: file.name } });
  };
  return { imported, props, root, nodes, confirm, choose };
}

describe("portable workflow template import", () => {
  it("previews a file and creates a draft only after confirmation", async () => {
    const { imported, root, nodes, confirm, choose } = mount();
    expect(confirm().props.disabled).toBe(true);
    await choose(new File([fixtureJson], "review.pogo-workflow.json"));
    await flush();
    expect(imported).not.toHaveBeenCalled();
    expect(text(nodes("workflow-template-preview")[0]!)).toContain(fixture.workflow.name);
    expect(text(root)).toContain(gt("mcpEvents.startNode.dataflow"));
    expect(text(root)).toContain(gt("agentWorkflowTemplate.bindEvents"));
    expect(text(root)).toContain(gt("policyPicker.modes.strict.label"));

    await click(confirm());
    expect(imported).toHaveBeenCalledOnce();
    expect(imported).toHaveBeenCalledWith(fixtureJson);
  });

  it("rejects malformed input and clears an earlier server error after a new file is chosen", async () => {
    const { imported, props, root, nodes, confirm, choose } = mount();
    await choose(new File([fixtureJson], "review.json")); await flush();
    await click(confirm());
    props.error = "Server rejected draft"; await flush();
    expect(text(root)).toContain("Server rejected draft");

    await choose(new File(["{}"], "unrelated.json")); await flush();
    expect(text(root)).toContain(gt("agentWorkflowTemplate.invalidFile"));
    expect(text(root)).not.toContain("Server rejected draft");
    expect(nodes("workflow-template-preview")).toHaveLength(0);
    expect(confirm().props.disabled).toBe(true);
    expect(imported).toHaveBeenCalledOnce();
  });

  it("ignores a pending read after closing and reopening", async () => {
    const { imported, props, nodes, confirm, choose } = mount();
    const old = new File([""], "old.json");
    const pending = deferred<string>();
    vi.spyOn(old, "text").mockReturnValue(pending.promise);
    const upload = choose(old);
    props.modelValue = false; await flush();
    props.modelValue = true; await flush();
    pending.resolve(fixtureJson);
    await upload; await flush();
    expect(nodes("workflow-template-preview")).toHaveLength(0);
    expect(confirm().props.disabled).toBe(true);
    expect(imported).not.toHaveBeenCalled();
  });
});
