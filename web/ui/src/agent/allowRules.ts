import { ref } from "vue";
import type { RuleGroup, RuleProblem, RuleSpec } from "@/api/types";
import { gt } from "@/i18n";

/**
 * Whether the list of rules is open (components/AllowRulesDialog.vue).
 * A page-wide switch rather than a prop passed down: the list is opened from
 * the notice that a rule was saved, the level menu, a step a rule refused.
 */
export const allowRulesOpen = ref(false);

/**
 * How many lists of rules this page has mounted: one in a conversation of an
 * Agent, none elsewhere. What offers to open the list asks this first.
 */
export const allowRulesMounted = ref(0);

/**
 * Where the list opens (board 67): a group, with a rule in it to light — the
 * notice after a card saved one; or the list with a command already tried —
 * a step a rule refused. By id, or by the name a person gave the group when
 * that is all the opener knows (what the model was told names it so).
 */
export interface AllowRulesTarget {
  group?: string;
  groupName?: string;
  rule?: string;
  command?: string;
}
export const allowRulesTarget = ref<AllowRulesTarget | null>(null);

function isTarget(value: unknown): value is AllowRulesTarget {
  return !!value && typeof value === "object" && ("group" in value || "groupName" in value || "rule" in value || "command" in value);
}

/** Opens the list; handed an event (a click handler's), it opens at the top. */
export function openAllowRules(target?: AllowRulesTarget | Event) {
  allowRulesTarget.value = isTarget(target) ? target : null;
  allowRulesOpen.value = true;
}

/** What a saved rule does to a command that matches it (web/policy_rules.go). */
export type RuleEffect = "allow" | "ask" | "deny";

/** A rule's effect; an allow rule is stored without one. */
export function ruleEffect(rule: Pick<RuleSpec, "effect">): RuleEffect {
  return rule.effect === "ask" || rule.effect === "deny" ? rule.effect : "allow";
}

/** What a rule names, in the list's words: the command itself, or "所有 git push … 命令". */
export function ruleWhat(rule: Pick<RuleSpec, "kind" | "command" | "prefix" | "pattern">): string {
  if (rule.kind === "prefix") return gt("allowRules.prefix", { prefix: (rule.prefix ?? []).join(" ") });
  if (rule.kind === "regex") return rule.pattern ?? "";
  return rule.command ?? "";
}

/**
 * A rule as the server labels it — the command of an exact rule, the words of
 * a prefix rule, a regex rule's pattern — in the reader's words, given the
 * command it was matched against: the command when it is that very command,
 * a pattern as it is written, else every command that starts so.
 */
const PREFIX_WORD = /^[A-Za-z0-9_][A-Za-z0-9._+:@-]*$/;
export function ruleLabelFor(label: string, command: string): string {
  const words = label.split(" ");
  // A prefix rule's label is one or two plain words (web/policy_rules.go prefixWord); anything else is a command or a pattern.
  if (label === command.trim() || words.length > 2 || !words.every(word => PREFIX_WORD.test(word))) return label;
  return gt("allowRules.prefix", { prefix: label });
}

/** The three groups the card-saved rules are in, by their effect. */
export const SAVED_GROUPS: Readonly<Record<string, RuleEffect>> = { "saved-allow": "allow", "saved-ask": "ask", "saved-deny": "deny" };

/**
 * A group's name: what a person named it, else the page's own words — a
 * saved group as the card says it ("以后都允许"), a preset as its check.
 */
export function groupName(group: Pick<RuleGroup, "id" | "kind" | "name">): string {
  if (group.name) return group.name;
  return defaultGroupName(group.id) ?? group.id;
}

/** The page's own name for a saved or preset group, by id. */
export function defaultGroupName(id: string): string | undefined {
  const saved = SAVED_GROUPS[id];
  if (saved) return gt(`allowRules.savedGroups.${saved}`);
  if (PRESET_IDS.includes(id)) return gt(`allowRules.autoChecks.labels.${id}`);
  return undefined;
}

export const PRESET_IDS: readonly string[] = ["dangerous", "ssh", "outbound", "escalation", "git_write", "external"];

/**
 * The refusals to save a rule that a person can do something about, in their
 * words. The rules endpoint names them by code; a card's answer reports the
 * server's sentence (web/gate.go "the rule was not saved (…)"), which starts
 * as below.
 */
const REFUSALS: readonly { code: string; starts: string }[] = [
  { code: "rule_secret", starts: "the command looks like it carries a credential" },
  { code: "rule_banned", starts: "this prefix would allow running anything" },
  { code: "rule_danger", starts: "a command flagged as risky cannot be saved" },
  { code: "rule_too_many", starts: "at most " },
];

/** Why a rule was not saved, in the reader's words where the reason is a known one. */
export function ruleRefusal(message: string, code?: string): string {
  const known = REFUSALS.find(item => item.code === code) ?? REFUSALS.find(item => message.startsWith(item.starts));
  return known ? gt(`allowRules.refusals.${known.code}`) : message;
}

/** The codes of a rule or a group not saved that the page words itself (web/policy_rules.go ruleErrorCode). */
const PROBLEMS = new Set([
  "rule_empty", "rule_pattern_shape", "rule_matches_all", "rule_anchor", "rule_too_broad", "rule_banned", "rule_danger",
  "rule_secret", "rule_too_many", "rule_note", "group_name", "group_effect", "group_too_many", "group_locked", "group_not_found",
]);
const REGEX_DETAILS = new Set([
  "missing_paren", "unexpected_paren", "missing_bracket", "perl_op", "backreference", "escape", "trailing_backslash",
  "repeat", "repeat_size", "char_class", "too_complex",
]);

/** A refusal from the rules endpoints, read off the error the request threw. */
export function problemOf(error: unknown): RuleProblem {
  const e = error as { message?: string; code?: string; details?: { detail?: string; expr?: string } } | undefined;
  return { code: e?.code ?? "", detail: e?.details?.detail, expr: e?.details?.expr, message: e?.message ?? String(error) };
}

/** A refusal in the reader's words; one the page does not know, as the server said it. */
export function problemText(problem: Partial<RuleProblem>): string {
  const code = problem.code ?? "";
  if (code === "rule_regex") {
    const detail = gt(`allowRules.problems.regex.${REGEX_DETAILS.has(problem.detail ?? "") ? problem.detail : "other"}`);
    return problem.expr ? gt("allowRules.problems.rule_regex_at", { detail, expr: problem.expr }) : gt("allowRules.problems.rule_regex", { detail });
  }
  if (PROBLEMS.has(code)) return gt(`allowRules.problems.${code}`);
  return problem.message ?? "";
}

/**
 * The rule that refused a step, from what the model was told (web/policy.go
 * denyRefusal): `Not run: the user has a saved rule to always refuse "git
 * push". …`, with ` (rule group "生产环境")` before the full stop when the
 * group has a name a person gave it. Labels are quoted the way Go quotes a
 * string; undefined for any other text.
 */
const DENY_REFUSAL = /^Not run: the user has a saved rule to always refuse ("(?:[^"\\]|\\.)*")(?: \(rule group ("(?:[^"\\]|\\.)*")\))?\./;
function unquote(quoted: string): string {
  try {
    return JSON.parse(quoted) as string;
  } catch {
    // An escape JSON does not read (\x41): the text between the quotes, its two common escapes undone.
    return quoted.slice(1, -1).replace(/\\(["\\])/g, "$1");
  }
}
export function deniedByRule(text: string): string | undefined {
  const quoted = DENY_REFUSAL.exec(text.trim())?.[1];
  return quoted === undefined ? undefined : unquote(quoted);
}
/** The group named in that sentence, when it names one. */
export function deniedByRuleGroup(text: string): string | undefined {
  const quoted = DENY_REFUSAL.exec(text.trim())?.[2];
  return quoted === undefined ? undefined : unquote(quoted);
}
