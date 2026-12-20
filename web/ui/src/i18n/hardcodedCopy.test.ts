import { describe, expect, it } from "vitest";
import ts from "typescript";
import { parse } from "@vue/compiler-sfc";
import { parse as parseTemplate, NodeTypes, type TemplateChildNode } from "@vue/compiler-dom";

const files = import.meta.glob<string>(["../**/*.ts", "../**/*.vue", "!../i18n/**", "!../**/*.test.ts"], { eager: true, query: "?raw", import: "default" });
const han = /\p{Script=Han}/u;
// These parse source-language data or immutable authored content, not UI copy.
const dataFiles: Record<string, string> = {
  "../agent/citePreview.ts": "Chinese evidence stopwords used to match original sources",
  "../agent/hostStatusCopy.ts": "Exact host reason matching before translation",
  "../agent/hostWorkflowDiagnostic.ts": "Exact host hint matching before translation",
  "../agent/workReport.ts": "Period words people type after /report, matched before translation",
  "../agent/docUpdate.ts": "The host's words a document task's prompt is made of, read back by the server (web/schedule_doc_update.go)",
  "../components/starterSample.ts": "Authored prompts exported as a sample document",
};
const protocolStrings: Record<string, readonly string[]> = {
  // Exact scoped task names accepted by the host, independent of display language.
  "../agent/dive/windowCommands.ts": ["关闭所有文件夹窗口", "关闭所有窗口", "最小化所有文件夹窗口", "最小化所有窗口"],
  // Exact unknown-receipt error from web/computer_operations.go, localized before display.
  "../agent/computerFailure.ts": ["操作已发出，未能核实结果。本次任务已停止，不会重复执行。"],
  "../agent/composerParts.ts": ["[资料："],
  "../agent/orderedInput.ts": ["[资料："],
  // The server's one name for every account's own assistant, matched before it is said in the reader's language.
  "../agent/superAssistantName.ts": ["我的助理"],
  "../agent/shortcutStructure.ts": ["[Office选区：", "；版本 ", "；来源 信息库 ", "；保存版本 ", "；只读选取；资料快照 ", "；包含未保存编辑", "[资料："],
  "../agent/toolPresentation.ts": ["用户拒绝了这次调用"],
  // tools/workspace_listing.go sends this delimiter for directory results in every locale.
  "../components/tools/LsResult.vue": ["\n\n[工作区概览]"],
  "../components/SentinelSheet.vue": ["[Pogo 哨兵任务]"],
};
function scriptCopy(source: string, path: string): string[] {
  const found: string[] = [];
  const ast = ts.createSourceFile(path, source, ts.ScriptTarget.Latest, true);
  function visit(node: ts.Node) {
    if (ts.isStringLiteralLike(node) || ts.isTemplateHead(node) || ts.isTemplateMiddle(node) || ts.isTemplateTail(node)) {
      if (han.test(node.text) && !protocolStrings[path]?.includes(node.text)) found.push(node.text);
    }
    ts.forEachChild(node, visit);
  }
  visit(ast);
  return found;
}
function templateCopy(source: string, path: string): string[] {
  const found: string[] = [];
  function visit(node: TemplateChildNode) {
    if (node.type === NodeTypes.TEXT && han.test(node.content)) found.push(node.content.trim());
    if (node.type === NodeTypes.INTERPOLATION) found.push(...scriptCopy(node.content.loc.source, path));
    if (node.type === NodeTypes.ELEMENT) {
      for (const prop of node.props) {
        if (prop.type === NodeTypes.ATTRIBUTE && prop.value && han.test(prop.value.content)) found.push(prop.value.content);
        if (prop.type === NodeTypes.DIRECTIVE && prop.exp) found.push(...scriptCopy(prop.exp.loc.source, path));
      }
      node.children.forEach(visit);
    }
  }
  parseTemplate(source).children.forEach(visit);
  return found;
}
describe("new product copy cannot bypass translation tables", () => {
  it("has no unreviewed Chinese literals in UI templates or script labels", () => {
    const remaining: string[] = [];
    for (const [path, source] of Object.entries(files)) {
      if (dataFiles[path]) continue;
      if (path.endsWith(".vue")) {
        const { descriptor } = parse(source);
        for (const block of [descriptor.script, descriptor.scriptSetup]) if (block) remaining.push(...scriptCopy(block.content, path).map(text => `${path}: ${text}`));
        if (descriptor.template) remaining.push(...templateCopy(descriptor.template.content, path).map(text => `${path}: ${text}`));
      } else remaining.push(...scriptCopy(source, path).map(text => `${path}: ${text}`));
    }
    expect(remaining).toEqual([]);
  });
});
