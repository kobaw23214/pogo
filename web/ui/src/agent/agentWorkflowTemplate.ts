import type { AgentWorkflowTemplate } from "@/api/agentWorkflows";

const format = "pogo.workflow-template";
const maxRequestBytes = 4 * 1024 * 1024;

export interface WorkflowTemplateFile {
  json: string;
  preview: AgentWorkflowTemplate;
}

function object(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

export async function readWorkflowTemplate(file: File): Promise<WorkflowTemplateFile> {
  const invalidFile = "agentWorkflowTemplate.invalidFile";
  const fileTooLarge = "agentWorkflowTemplate.fileTooLarge";
  if (file.size > maxRequestBytes) throw new Error(fileTooLarge);

  let parsed: unknown;
  let json: string;
  try {
    json = new TextDecoder("utf-8", { fatal: true }).decode(await file.arrayBuffer());
    parsed = JSON.parse(json);
  } catch {
    throw new Error(invalidFile);
  }
  if (!object(parsed) || parsed.format !== format) throw new Error(invalidFile);
  // Version 2 also names the skills the steps use, so the importing instance
  // can find its own skill of the same name.
  if (parsed.version !== 1 && parsed.version !== 2) throw new Error("agentWorkflowTemplate.unsupportedVersion");
  const workflow = parsed.workflow;
  if (!object(workflow) || typeof workflow.name !== "string" || !workflow.name.trim() || !Array.isArray(workflow.steps)) {
    throw new Error(invalidFile);
  }
  if (workflow.start_mode !== undefined && workflow.start_mode !== "manual" && workflow.start_mode !== "dataflow") throw new Error(invalidFile);
  if (workflow.tool_approval_mode !== undefined && workflow.tool_approval_mode !== "standard" && workflow.tool_approval_mode !== "strict" && workflow.tool_approval_mode !== "auto") throw new Error(invalidFile);
  // Use the parsed object only for preview. The original JSON retains the
  // precision of numeric constants embedded in the workflow.
  const body = JSON.stringify({ action: "import_template", request_id: "0".repeat(36), template_json: json });
  if (new TextEncoder().encode(body).length > maxRequestBytes) throw new Error(fileTooLarge);
  return { json, preview: parsed as unknown as AgentWorkflowTemplate };
}

export function downloadWorkflowTemplate(json: string) {
  const { workflow } = JSON.parse(json) as AgentWorkflowTemplate;
  const name = Array.from(workflow.name.replace(/[<>:"/\\|?*\p{Cc}]/gu, "-").trim().replace(/^\.+|\.+$/g, "")).slice(0, 50).join("");
  const blob = new Blob([json], { type: "application/json" });
  const url = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = url;
  link.download = `${name || "workflow"}.pogo-workflow.json`;
  link.hidden = true;
  try {
    document.body.append(link);
    link.click();
  } finally {
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  }
}
