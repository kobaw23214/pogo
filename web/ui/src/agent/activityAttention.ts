import { effectScope, getCurrentScope, onScopeDispose, shallowReactive, watchEffect, type EffectScope } from "vue";
import type { Composer } from "vue-i18n";
import { gt, i18n } from "@/i18n";

export interface ActivityAttentionInput {
  sessionId?: string;
  enabled: boolean;
  approvalIds: readonly string[];
  answerIds: readonly string[];
  /** Anything else waiting on the user: a decision a session's report asks
   * for (docs/assistant-mode-p0.md). */
  otherIds?: readonly string[];
  /** How many conversations the requests come from, when several callers were
   * merged into this one; absent means one. */
  conversations?: number;
}

export interface ActivityAttentionTitleTarget {
  title: string;
  head?: Node | null;
  documentElement?: Node | null;
}

/** The app's name, the tail of every page's own title ("代码讲解 · pogo"). */
const APP = "pogo";
const APP_TAIL = ` · ${APP}`;

/**
 * The title while something waits on the user, and the words that follow the
 * prefix in it (ui-details 42). One kind of request, from one conversation,
 * is about the page: "(1) 等你确认 · 代码讲解" — the page's own name, without
 * the app's. More than one kind, or more than one conversation, is about the
 * app: "(3) 有事等你 · pogo". A page whose title is not "<name> · pogo" keeps
 * its title whole. null when nothing waits.
 *
 * The categories have separate request namespaces. Repeated instances of the
 * same approval/question in the transcript and sticky bar count only once.
 */
function attentionTitle(title: string, input: ActivityAttentionInput): { text: string; subject: string } | null {
  if (!input.enabled || !input.sessionId?.trim()) return null;
  const unique = (ids: readonly string[]) => new Set(ids.filter(id => typeof id === "string" && id.trim().length > 0)).size;
  const approvals = unique(input.approvalIds), answers = unique(input.answerIds), others = unique(input.otherIds ?? []);
  if (!approvals && !answers && !others) return null;
  const several = (input.conversations ?? 1) > 1;
  const kind = others || (approvals && answers) || several ? "mixed" : approvals ? "approval" : "answer";
  const named = title.endsWith(APP_TAIL) && title.length > APP_TAIL.length;
  const subject = !named ? title : kind === "mixed" ? APP : title.slice(0, -APP_TAIL.length);
  return { text: gt(`activityRun.attention.${kind}`, { n: approvals + answers + others, title: subject }), subject };
}

export function formatActivityAttention(title: string, input: ActivityAttentionInput): string {
  return attentionTitle(title, input)?.text ?? title;
}

/** One input from several: the conversation on screen and the assistant's
 * sessions elsewhere may report the same request, which counts once. */
export function mergeActivityAttention(inputs: readonly ActivityAttentionInput[]): ActivityAttentionInput {
  const live = inputs.filter(input => input.enabled && input.sessionId?.trim());
  // A request two callers both report is one request, in one conversation: a
  // caller counts as another conversation only for what nobody else reported.
  const seen = new Set<string>();
  let conversations = 0;
  for (const input of live) {
    const own = [...input.approvalIds, ...input.answerIds, ...(input.otherIds ?? [])].filter(id => typeof id === "string" && id.trim() && !seen.has(id));
    for (const id of own) seen.add(id);
    if (own.length) conversations += Math.max(1, input.conversations ?? 1);
  }
  return {
    sessionId: live.length ? "merged" : undefined,
    enabled: live.length > 0,
    approvalIds: live.flatMap(input => input.approvalIds),
    answerIds: live.flatMap(input => input.answerIds),
    otherIds: live.flatMap(input => input.otherIds ?? []),
    conversations,
  };
}

/** Owns only the prefix it rendered. A route or another title writer may
 * replace/append to document.title while the pending state remains active. */
export function createActivityAttention(target: ActivityAttentionTitleTarget) {
  let current: ActivityAttentionInput = { enabled: false, approvalIds: [], answerIds: [] };
  let base = target.title;
  let rendered: string | undefined;
  let prefix = "";
  let disposed = false;
  function unprefix(value: string) {
    if (rendered !== undefined && value === rendered) return base;
    return prefix && value.startsWith(prefix) ? value.slice(prefix.length) : value;
  }
  function refresh() {
    if (disposed) return;
    base = unprefix(target.title);
    const waiting = attentionTitle(base, current);
    const next = waiting?.text ?? base;
    rendered = waiting ? next : undefined;
    // Current translations put the words that follow last. Restrict ownership
    // to the known exact prefix; never strip arbitrary parenthesized user titles.
    prefix = waiting && next.endsWith(waiting.subject) ? next.slice(0, next.length - waiting.subject.length) : "";
    if (target.title !== next) target.title = next;
  }
  function update(input: ActivityAttentionInput) { current = input; refresh(); }
  function dispose() {
    if (disposed) return;
    const clean = unprefix(target.title);
    if (target.title !== clean) target.title = clean;
    disposed = true;
  }
  return { update, refresh, dispose };
}

interface SharedAttention {
  controller: ReturnType<typeof createActivityAttention>;
  sources: Map<number, () => ActivityAttentionInput>;
  scope: EffectScope;
  observer?: MutationObserver;
}
/** One title owner per target, whatever number of views report to it: two
 * owners would each take the other's prefix for part of the title. */
const sharedAttention = new WeakMap<ActivityAttentionTitleTarget, SharedAttention>();
let attentionSerial = 0;

/** Reactive title-only attention. No browser notification or permission request
 * is involved, and a fresh mount recomputes from current pending facts. Every
 * caller on the same target reports into one prefix (mergeActivityAttention). */
export function useActivityAttention(
  input: () => ActivityAttentionInput,
  target: ActivityAttentionTitleTarget | undefined = typeof document === "undefined" ? undefined : document,
) {
  if (!target) return { refresh: () => {}, dispose: () => {} };
  let shared = sharedAttention.get(target);
  if (!shared) {
    const controller = createActivityAttention(target);
    const sources = shallowReactive(new Map<number, () => ActivityAttentionInput>());
    // Detached: it lives as long as any caller, not as long as the first.
    const scope = effectScope(true);
    scope.run(() => watchEffect(() => {
      // Explicitly track locale even if a translator implementation caches t().
      void (i18n.global as unknown as Composer).locale.value;
      controller.update(mergeActivityAttention([...sources.values()].map(source => source())));
    }));
    const node = target.head ?? target.documentElement;
    const observer = typeof MutationObserver !== "undefined" && node
      ? new MutationObserver(() => controller.refresh()) : undefined;
    observer?.observe(node!, { childList: true, subtree: true, characterData: true });
    shared = { controller, sources, scope, observer };
    sharedAttention.set(target, shared);
  }
  const owner = shared;
  const id = ++attentionSerial;
  const apply = () => owner.controller.update(mergeActivityAttention([...owner.sources.values()].map(source => source())));
  owner.sources.set(id, input);
  apply();
  let disposed = false;
  function dispose() {
    if (disposed) return;
    disposed = true;
    owner.sources.delete(id);
    if (owner.sources.size) { apply(); return; }
    owner.scope.stop(); owner.observer?.disconnect(); owner.controller.dispose();
    if (sharedAttention.get(target!) === owner) sharedAttention.delete(target!);
  }
  if (getCurrentScope()) onScopeDispose(dispose);
  return { refresh: owner.controller.refresh, dispose };
}
