import { describe, expect, it } from "vitest";
import { readWorkflowTemplate } from "./agentWorkflowTemplate";

const template = {
  format: "pogo.workflow-template",
  version: 1,
  workflow: { name: "数据整理", start_mode: "dataflow", steps: [{ id: "review", kind: "confirm" }] },
  layout: { positions: { review: { x: 10, y: 20 } } },
};
const file = (value: unknown) => new File([JSON.stringify(value)], "工作流.pogo-workflow.json");

describe("workflow template file", () => {
  it("reads a UTF-8 template with layout and preserves its dataflow start", async () => {
    await expect(readWorkflowTemplate(file(template))).resolves.toEqual({ json: JSON.stringify(template), preview: template });
  });

  it("retains integer constants beyond JavaScript numeric precision in the imported bytes", async () => {
    const json = '{"format":"pogo.workflow-template","version":1,"workflow":{"name":"Exact","steps":[{"id":"script","kind":"code","code":{"inputs":{"id":{"value":9007199254740993}}}}]}}';
    const result = await readWorkflowTemplate(new File([json], "workflow.json"));
    expect(result.json).toBe(json);
  });

  it("rejects invalid JSON and reports unsupported versions separately", async () => {
    await expect(readWorkflowTemplate(new File(["not JSON"], "workflow.json"))).rejects.toThrow("agentWorkflowTemplate.invalidFile");
    await expect(readWorkflowTemplate(file({ ...template, version: 3 }))).rejects.toThrow("agentWorkflowTemplate.unsupportedVersion");
  });

  it("reads a version 2 template that names the skills its steps use", async () => {
    const named = { ...template, version: 2, resources: { skills: { "21f7670a5e5b602b5c07c5f54e9088a3": { name: "ioc-expand" } } } };
    await expect(readWorkflowTemplate(file(named))).resolves.toEqual({ json: JSON.stringify(named), preview: named });
  });

  it("counts UTF-8 bytes including the import request envelope", async () => {
    const candidate = { ...template, workflow: { ...template.workflow, description: "" } };
    const count = Math.floor((4 * 1024 * 1024 - file(candidate).size) / 3);
    candidate.workflow.description = "数".repeat(count);
    const input = file(candidate);
    expect(input.size).toBeLessThanOrEqual(4 * 1024 * 1024);
    await expect(readWorkflowTemplate(input)).rejects.toThrow("agentWorkflowTemplate.fileTooLarge");
  });
});
