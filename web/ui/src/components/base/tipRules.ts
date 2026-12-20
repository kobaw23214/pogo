import { parse } from "@vue/compiler-sfc";

/**
 * "A tip is v-tip, not title=", as code. For the guard test and for
 * scripts/title-to-tip.mjs only — it reads the template compiler, so nothing
 * in the app imports it.
 *
 * title= on a native element is the browser's own tooltip: it takes over a
 * second, cannot be styled, never appears for a keyboard, and is the only
 * name an icon-only button has. v-tip replaces all four. Three things are not
 * touched:
 *
 *   a component's `title` prop  (<el-dialog title>, <StudioPageHead title>)
 *                               is that component's own business;
 *   <iframe title>              is the frame's accessible name, which is what
 *                               title is for there;
 *   a bound :style or script    is not an attribute.
 */

/** Native elements on which title= is left alone. */
const KEEP_TITLE = new Set(["iframe"]);
/** Form fields: a tip cannot name them (aria-label would outrank their label), so the rewrite says the name itself. */
const FIELDS = new Set(["input", "textarea", "select"]);

export interface TitleFinding {
  /** Offset of the attribute in the file. */
  index: number;
  /** The attribute as written: title="…" or :title="…". */
  found: string;
  /** What replaces it. */
  fix: string;
  tag: string;
}

// The template AST's node and prop kinds, by the compiler's numbering.
const ELEMENT = 1;
const ATTRIBUTE = 6;
const DIRECTIVE = 7;
const NATIVE = 0;

interface AstProp {
  type: number;
  name: string;
  loc: { start: { offset: number }; end: { offset: number }; source: string };
  value?: { content: string };
  arg?: { content?: string };
  exp?: { loc: { source: string } };
}
interface AstNode {
  type: number;
  tag?: string;
  tagType?: number;
  props?: AstProp[];
  children?: AstNode[];
  branches?: AstNode[];
}

const isTitle = (prop: AstProp) =>
  (prop.type === ATTRIBUTE && prop.name === "title") || (prop.type === DIRECTIVE && prop.name === "bind" && prop.arg?.content === "title");
const names = (prop: AstProp) =>
  (prop.type === ATTRIBUTE && (prop.name === "aria-label" || prop.name === "aria-labelledby")) ||
  (prop.type === DIRECTIVE && prop.name === "bind" && (prop.arg?.content === "aria-label" || prop.arg?.content === "aria-labelledby"));

/** Every title= on a native element of a component's template, with its v-tip replacement. */
export function findNativeTitles(source: string, filename = "component.vue"): TitleFinding[] {
  const ast = parse(source, { filename }).descriptor.template?.ast as AstNode | undefined;
  if (!ast) return [];
  const findings: TitleFinding[] = [];
  const visit = (node: AstNode) => {
    if (node.type === ELEMENT && node.tagType === NATIVE && node.tag && !KEEP_TITLE.has(node.tag)) {
      for (const prop of node.props ?? []) {
        if (!isTitle(prop)) continue;
        const expression = prop.type === ATTRIBUTE ? `'${(prop.value?.content ?? "").replace(/\\/g, "\\\\").replace(/'/g, "\\'")}'` : (prop.exp?.loc.source ?? "''");
        const named = (node.props ?? []).some(names);
        const fix = FIELDS.has(node.tag) && !named ? `v-tip="${expression}" :aria-label="${expression}"` : `v-tip="${expression}"`;
        findings.push({ index: prop.loc.start.offset, found: prop.loc.source, fix, tag: node.tag });
      }
    }
    for (const child of node.children ?? []) visit(child);
    for (const branch of node.branches ?? []) visit(branch);
  };
  visit(ast);
  return findings.sort((a, b) => a.index - b.index);
}

const IMPORT = 'import { vTip } from "@/components/base/tip";';

/** Rewrite a component: each finding replaced, and the directive imported if it is not already in scope. */
export function titlesToTips(source: string, filename = "component.vue"): string {
  const findings = findNativeTitles(source, filename);
  if (!findings.length) return source;
  let out = source;
  for (const finding of [...findings].reverse()) out = out.slice(0, finding.index) + finding.fix + out.slice(finding.index + finding.found.length);
  const setup = /<script\b[^>]*\bsetup\b[^>]*>/.exec(out);
  if (!setup) throw new Error(`${filename}: v-tip needs a <script setup> to import it into`);
  const body = out.slice(setup.index + setup[0].length, out.indexOf("</script>", setup.index));
  if (/\bvTip\b/.test(body)) return out;
  const at = setup.index + setup[0].length;
  return `${out.slice(0, at)}\n${IMPORT}${out.slice(at)}`;
}

/**
 * Components not held to the rule yet, with the reason; the same list in
 * spirit as styles/styleExemptions.ts. Paths are relative to src/.
 */
export const TIP_EXEMPT: Readonly<Record<string, string>> = {};
