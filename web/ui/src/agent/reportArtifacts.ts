import MarkdownIt from "markdown-it";
import { parseHTMLArtifact, resolveHTMLArtifact, type HTMLArtifactSpec } from "./htmlArtifact";
import type { TimelineCall } from "./timeline";
import type { WorkspaceFileScope } from "./workspaceFileNavigation";

let markdown: InstanceType<typeof MarkdownIt> | undefined;

/** Only top-level fences become preview cards in MarkdownView. */
export function previewSpecs(text: string, onSpec?: (spec: HTMLArtifactSpec, lines: [number, number]) => void) {
  if (!/html-preview/i.test(text)) return [];
  markdown ??= new MarkdownIt();
  return markdown.parse(text, {}).flatMap(token => {
    if (token.level || token.type !== "fence" || !/^html-preview(?:\s|$)/i.test(token.info.trim())) return [];
    const spec = parseHTMLArtifact(token.content);
    if (spec && token.map) onSpec?.(spec, token.map);
    return spec ? [spec] : [];
  });
}

/** Keep successful reports visible even if the assistant omitted the preview
 *  from its conclusion. Use the receipt, never paths from the tool input. */
export function reportArtifacts(calls: readonly TimelineCall[], answer: string, scope: WorkspaceFileScope) {
  const reports = new Map<string, string>();
  for (const call of calls) {
    const result = call.result;
    if (call.name !== "report_page" || call.running || !result || result.is_error) continue;
    // Earlier versions carried the preview block only in the text receipt.
    const spec = result.details ? parseHTMLArtifact(JSON.stringify(result.details)) : previewSpecs(result.text)[0];
    if (!spec || !/^reports\/[^/\\?#%]+\.html$/i.test(spec.path)) continue;
    const report = resolveHTMLArtifact(spec, scope);
    if (report) reports.set(report.fullPath, JSON.stringify(spec));
  }
  if (reports.size) {
    for (const spec of previewSpecs(answer)) {
      const shown = resolveHTMLArtifact(spec, scope);
      if (shown) reports.delete(shown.fullPath);
    }
  }
  return Array.from(reports, ([path, source]) => ({ path, source }));
}
