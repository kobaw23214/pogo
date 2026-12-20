// What the Web services settings page edits: a draft of the policy, what each
// field comes to while it is not set, and which values the page offers for it.
// Plain functions; useWebServicesAdmin.ts holds the state.
import type { CapabilityView, PolicyField, ServiceLimits, WebServicePolicy, WebServicesState } from "@/api/webServicesAdmin";

export const POLICY_FIELDS: readonly PolicyField[] = [
  "default_lease_seconds", "max_per_session", "max_per_user", "max_total", "internal_port", "cpus", "memory_mib",
  "max_cpus", "max_memory_mib", "max_pids_limit", "max_start_timeout_seconds", "max_services_per_user", "max_service_lease_seconds",
  "max_builds_per_user", "max_previews_per_user", "build_cpus", "build_memory_mib", "build_seconds", "build_disk_mib",
];

/** A field's number as it is stored; one that is not set is zero. */
export function stored(policy: WebServicePolicy, field: PolicyField): number {
  return policy[field] ?? 0;
}

export function changedFields(saved: WebServicePolicy, draft: WebServicePolicy): PolicyField[] {
  return POLICY_FIELDS.filter((field) => stored(saved, field) !== stored(draft, field));
}

/** A copy of the policy with one field set, or with it not set (zero). A field
 *  the page does not know is kept: a save replaces the policy whole. */
export function withField(policy: WebServicePolicy, field: PolicyField, value: number): WebServicePolicy {
  const next = { ...policy };
  if (value === 0) delete (next as Partial<WebServicePolicy>)[field];
  else next[field] = value;
  return next;
}

/** The draft's own changes on top of a policy that was saved in the meantime. */
export function rebase(draft: WebServicePolicy, before: WebServicePolicy, after: WebServicePolicy): WebServicePolicy {
  return changedFields(before, draft).reduce((next, field) => withField(next, field, stored(draft, field)), { ...after });
}

/** Says whether two drafts ask for the same; a preview answers for one of them. */
export function draftKey(saved: WebServicePolicy, draft: WebServicePolicy): string {
  return JSON.stringify([saved, draft].map((policy) => POLICY_FIELDS.map((field) => stored(policy, field))));
}

type Fallbacks = Partial<Record<PolicyField, number>>;

const BUILD_FIELDS = { build_cpus: "cpus", build_memory_mib: "memory_mib", build_seconds: "seconds", build_disk_mib: "disk_mib" } as const;
type BuildField = keyof typeof BUILD_FIELDS;
export const isBuildField = (field: PolicyField): field is BuildField => field in BUILD_FIELDS;

/** The policy on the page beside the one that is saved, and what the fields
 *  that are not set come to in each. */
export interface PolicySheet {
  saved: WebServicePolicy;
  draft: WebServicePolicy;
  defaults: Fallbacks;
  draftDefaults: Fallbacks;
}

/**
 * The sheet for a draft. A ceiling's default is known while it is not set: the
 * server resolves it, and for the draft it resolves it again in a preview,
 * because a ceiling that is not set never falls below the default it bounds. A
 * build's default is the runner's own number, which the runner reports whether
 * the policy sets one or not.
 */
export function policySheet(state: WebServicesState, draft: WebServicePolicy, view: CapabilityView | null, previewed?: ServiceLimits | null): PolicySheet {
  const saved = state.settings;
  const defaults: Fallbacks = {};
  for (const [name, value] of Object.entries(state.limits ?? {})) {
    if (stored(saved, name as PolicyField) === 0) defaults[name as PolicyField] = value as number;
  }
  for (const field of Object.keys(BUILD_FIELDS) as BuildField[]) {
    const part = BUILD_FIELDS[field];
    const own = view?.build_limits?.[part] ?? (stored(saved, field) === 0 ? state.build_limits?.[part] : undefined);
    if (own !== undefined) defaults[field] = own;
  }
  return { saved, draft, defaults, draftDefaults: { ...defaults, ...previewed } };
}

/** The number in force now: the one that is set, else what it comes to without. */
export function savedValue(sheet: PolicySheet, field: PolicyField): number {
  return stored(sheet.saved, field) || sheet.defaults[field] || 0;
}

/** The number on the page. */
export function draftValue(sheet: PolicySheet, field: PolicyField): number {
  return stored(sheet.draft, field) || sheet.draftDefaults[field] || 0;
}

/**
 * The draft with a value chosen from the list. The value in force now puts the
 * field back exactly as it is saved, so that choosing it again is no change; a
 * build's default is the runner's number, and choosing it follows the runner.
 */
export function choose(sheet: PolicySheet, field: PolicyField, value: number): WebServicePolicy {
  if (value === savedValue(sheet, field)) return withField(sheet.draft, field, stored(sheet.saved, field));
  if (isBuildField(field) && value === sheet.defaults[field]) return withField(sheet.draft, field, 0);
  return withField(sheet.draft, field, value);
}

const HOUR = 3600;
const DAY = 24 * HOUR;
const GB = 1024;

/** The values the page offers. The server accepts more (webservice/policy.go). */
const OFFERED: Record<PolicyField, readonly number[]> = {
  cpus: [0.25, 0.5, 1, 2, 4, 8],
  max_cpus: [0.5, 1, 2, 4, 8],
  memory_mib: [128, 256, 512, GB, 2 * GB, 4 * GB, 8 * GB, 16 * GB],
  max_memory_mib: [512, GB, 2 * GB, 4 * GB, 8 * GB, 16 * GB],
  max_pids_limit: [128, 256, 512, 1024, 2048, 4096],
  max_start_timeout_seconds: [60, 120, 300, 600, 900, 1800],
  internal_port: [3000, 5000, 8000, 8080, 8501, 8888, 9000],
  max_previews_per_user: [1, 2, 3, 4, 5, 10],
  max_services_per_user: [1, 2, 5, 10, 20, 50, 100],
  max_service_lease_seconds: [0, 7 * DAY, 30 * DAY, 90 * DAY, 180 * DAY, 365 * DAY],
  default_lease_seconds: [HOUR, 2 * HOUR, 6 * HOUR, 12 * HOUR, DAY, 3 * DAY, 7 * DAY, 30 * DAY, 90 * DAY, 365 * DAY],
  max_per_session: [1, 2, 3, 4, 6, 8, 10, 20],
  max_per_user: [1, 2, 4, 6, 8, 10, 20, 50],
  max_total: [4, 8, 16, 32, 64, 128, 256],
  max_builds_per_user: [1, 2, 4, 8, 16, 32],
  build_cpus: [0.5, 1, 2, 4, 8],
  build_memory_mib: [512, GB, 2 * GB, 4 * GB, 8 * GB, 16 * GB],
  build_seconds: [300, 600, 900, 1200, 1800, 2700, 3600],
  build_disk_mib: [GB, 2 * GB, 4 * GB, 8 * GB, 16 * GB, 32 * GB],
};

/** A default and the ceiling it stays under. */
const CEILING_OF = { cpus: "max_cpus", memory_mib: "max_memory_mib" } as const;
const DEFAULT_OF = { max_cpus: "cpus", max_memory_mib: "memory_mib" } as const;

/** What a list of numbers is read from and chosen in: the policy's. */
export interface LimitStore {
  saving: { readonly value: boolean };
  valueOf(field: string): number;
  choices(field: string): Choice[];
  set(field: string, value: number): void;
}

export interface Choice {
  value: number;
  /** Not to be chosen: a default above its ceiling, or the other way round. */
  disabled: boolean;
  /** The runner's own number, which choosing it follows. */
  isDefault: boolean;
}

/** What the list of one field offers; the values in force are always in it. */
export function choicesFor(sheet: PolicySheet, field: PolicyField): Choice[] {
  const runners = isBuildField(field) ? sheet.defaults[field] : undefined;
  const held = [savedValue(sheet, field), draftValue(sheet, field), ...(runners ? [runners] : [])];
  // Zero is only "does not expire"; a field that cannot be zero is not offered it.
  const values = [...new Set([...OFFERED[field], ...held])].filter((value) => value > 0 || OFFERED[field].includes(0)).sort((a, b) => a - b);
  const most = field in CEILING_OF ? draftValue(sheet, CEILING_OF[field as keyof typeof CEILING_OF]) : 0;
  const least = field in DEFAULT_OF ? draftValue(sheet, DEFAULT_OF[field as keyof typeof DEFAULT_OF]) : 0;
  return values.map((value) => ({ value, disabled: (most > 0 && value > most) || value < least, isDefault: value === runners }));
}
