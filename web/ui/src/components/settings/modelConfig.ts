/**
 * providers.json as the form sees it, and back again.
 *
 * Pure and Vue-free: the rows a page edits, built from a file and projected
 * onto one. The store (useModelService.ts) holds the rows; this module is the
 * only place that knows which of the file's fields the form models — and
 * that the rest must survive a save (carry.ts).
 */
import type { ModelFileEntry } from "@/api/types";
import { unmodeled, type Unmodeled } from "./carry";

// A provider row in the form: the file's fields plus the key value typed this
// visit ("" = leave the environment alone) and the server's current view of
// whether the key variable resolves. The key itself never comes back from the
// server — only that one is there. Headers are edited as ordered pairs because
// a Record's order is invisible to the user otherwise.
//
// A header named for a credential, and the password or key inside an address,
// arrive as a stand-in (savedSecret.ts) and are sent back as one: the row
// holds the text "********", never the value.
export interface ProviderRow {
  /** The row's identity while the page is open: a rename is one change to one
   *  row, not a row gone and another arrived. Never written to the file. */
  uid: number;
  name: string;
  /** The name the server has this provider saved under; "" for a row added in
   *  the form. It is where the server finds the row's hidden values once the
   *  form has renamed it. */
  savedName: string;
  baseUrl: string;
  keyEnv: string;
  baseUrlEnv: string;
  headers: { k: string; v: string }[];
  allowInsecureHttp: boolean;
  extraBody: string;
  keyValue: string;
  configured: boolean;
  /** The stand-in an installation without keys ships (board 65): written
   *  back as it is, never tested, and its models are not connected. */
  placeholder: boolean;
  /** The server's word on whether the variable named by the saved key_env
   *  has a value in the environment it was started with — what a restart
   *  reads again. Undefined when it was not asked (no variable, new row). */
  keyEnvFromEnvironment?: boolean;
  /** The row came from the file on the server, so `configured` is the
   *  server's word; a row added in the form has not been judged yet. */
  saved: boolean;
  /** The entry's fields this form has no control for (timeout_seconds, …). */
  rest: Unmodeled;
}

export interface ModelRow {
  /** As on a provider row. */
  uid: number;
  compatibility?: ModelFileEntry["compatibility"];
  id: string;
  provider: string;
  contextWindow: number | undefined;
  maxTokens: number | undefined;
  // Tri-state like the file's field: undefined = auto (judge by the id),
  // true/false the explicit override.
  vision: boolean | undefined;
  /** The entry's fields this form has no control for (aliases, price, …). */
  rest: Unmodeled;
}

/** Everything the form holds about one providers.json. */
export interface ModelConfigForm {
  providers: ProviderRow[];
  models: ModelRow[];
  defaultModel: string;
  visionModel: string;
  /** Top-level fields of the file beyond the four the form edits. */
  rest: Unmodeled;
}

/** What the server knows about a provider beyond the file. */
export interface ProviderLive {
  keyValue: string;
  configured: boolean;
  keyEnvFromEnvironment: boolean | undefined;
  saved: boolean;
  savedName: string;
}

const PROVIDER_FIELDS = ["base_url", "key_env", "base_url_env", "headers", "extra_body", "allow_insecure_http", "placeholder"] as const;
const MODEL_FIELDS = ["compatibility", "id", "provider", "context_window", "max_tokens", "vision"] as const;
const FILE_FIELDS = ["default", "vision_model", "providers", "models"] as const;

let lastUid = 0;
/** A fresh row identity. */
export function nextRowUid(): number {
  lastUid += 1;
  return lastUid;
}

function record(value: unknown): Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value) ? (value as Record<string, unknown>) : {};
}

function positive(value: unknown): number | undefined {
  return typeof value === "number" && value > 0 ? value : undefined;
}

export function blankProviderRow(): ProviderRow {
  return {
    uid: nextRowUid(),
    name: "", savedName: "", baseUrl: "", keyEnv: "", baseUrlEnv: "",
    headers: [], allowInsecureHttp: false, extraBody: "",
    keyValue: "", configured: false, placeholder: false, saved: false, rest: {},
  };
}

export function blankModelRow(provider: string): ModelRow {
  return { uid: nextRowUid(), id: "", provider, contextWindow: undefined, maxTokens: undefined, vision: undefined, rest: {} };
}

/** One provider entry of the file as a row. Tolerant of what a hand-edited
 *  raw text can hold: a missing field is empty, a non-string is its text. */
export function providerRowFromEntry(name: string, entry: unknown, live?: Partial<ProviderLive> & { uid?: number }): ProviderRow {
  const pf = record(entry);
  return {
    uid: live?.uid ?? nextRowUid(),
    name,
    // Only what was read from the server is saved under a name: a row the raw
    // text introduced has no hidden values to be found anywhere.
    savedName: live?.savedName ?? "",
    baseUrl: String(pf.base_url ?? ""),
    keyEnv: String(pf.key_env ?? ""),
    baseUrlEnv: pf.base_url_env ? String(pf.base_url_env) : "",
    headers: Object.entries(record(pf.headers)).map(([k, v]) => ({ k, v: String(v) })),
    allowInsecureHttp: !!pf.allow_insecure_http,
    extraBody: pf.extra_body ? JSON.stringify(pf.extra_body) : "",
    keyValue: live?.keyValue ?? "",
    configured: live?.configured ?? false,
    placeholder: pf.placeholder === true,
    ...(live?.keyEnvFromEnvironment === undefined ? {} : { keyEnvFromEnvironment: live.keyEnvFromEnvironment }),
    saved: live?.saved ?? true,
    rest: unmodeled(pf, PROVIDER_FIELDS),
  };
}

export function modelRowFromEntry(entry: unknown, uid?: number): ModelRow {
  const m = record(entry);
  return {
    uid: uid ?? nextRowUid(),
    compatibility: m.compatibility as ModelFileEntry["compatibility"],
    id: String(m.id ?? ""),
    provider: String(m.provider ?? ""),
    contextWindow: positive(m.context_window),
    maxTokens: positive(m.max_tokens),
    vision: typeof m.vision === "boolean" ? m.vision : undefined,
    rest: unmodeled(m, MODEL_FIELDS),
  };
}

/** The top-level fields of a file the form does not edit. */
export function fileRest(file: unknown): Unmodeled {
  return unmodeled(file, FILE_FIELDS);
}

/** The extra body of a provider row as an object, or why it is not one. */
export function parseExtraBody(text: string): { ok: true; value: Record<string, unknown> | null } | { ok: false; reason: "json" | "object" } {
  if (!text.trim()) return { ok: true, value: null };
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    return { ok: false, reason: "json" };
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return { ok: false, reason: "object" };
  return { ok: true, value: parsed as Record<string, unknown> };
}

/** The first provider whose extra body would not survive the server's
 *  decoder: free-form JSON in a textarea is checked before the save leaves
 *  the browser. */
export function extraBodyProblem(providers: readonly ProviderRow[]): { name: string; reason: "json" | "object" } | null {
  for (const p of providers) {
    const parsed = parseExtraBody(p.extraBody);
    if (!parsed.ok) return { name: p.name || "?", reason: parsed.reason };
  }
  return null;
}

/** FNV-1a, as six hex digits: enough to tell a handful of names apart. */
function shortHash(text: string): string {
  let h = 0x811c9dc5;
  for (const char of text) {
    h ^= char.codePointAt(0) ?? 0;
    h = Math.imul(h, 0x01000193) >>> 0;
  }
  return h.toString(16).toUpperCase().padStart(8, "0").slice(0, 6);
}

/**
 * A variable name for a provider's key, made from the provider's name:
 * "my-gateway" gives MY_GATEWAY_API_KEY, the naming deploy.env already
 * follows.
 *
 * A name with no Latin letter or digit in it has nothing to make a variable
 * from; it gets one from a hash of the name instead. Two such providers must
 * not end up sharing a variable, and with it a key.
 */
export function keyEnvFor(name: string): string {
  const trimmed = name.trim();
  if (!trimmed) return "";
  let stem = trimmed.toUpperCase().replace(/[^A-Z0-9]+/g, "_").replace(/^_+|_+$/g, "");
  if (!stem) stem = `PROVIDER_${shortHash(trimmed)}`;
  else if (/^[0-9]/.test(stem)) stem = `P_${stem}`;
  return `${stem}_API_KEY`;
}

/** The variable a provider's key is read from. A key typed for a provider that
 *  names no variable needs one to live in, or the request would never carry
 *  it: it takes one made from the provider's name. */
export function effectiveKeyEnv(p: ProviderRow): string {
  return p.keyEnv.trim() || (p.keyValue.trim() ? keyEnvFor(p.name) : "");
}

/** One provider row as its entry in the file, or null for a row with no name
 *  (a row still being typed). Throws on an extra body that does not parse,
 *  unless told to keep its text instead. */
export function providerEntry(p: ProviderRow, lenient = false): Record<string, unknown> | null {
  if (!p.name.trim()) return null;
  const entry: Record<string, unknown> = {
    ...p.rest,
    base_url: p.baseUrl.trim(),
    key_env: effectiveKeyEnv(p),
  };
  if (p.baseUrlEnv.trim()) entry.base_url_env = p.baseUrlEnv.trim();
  const headers: Record<string, string> = {};
  for (const h of p.headers) {
    if (h.k.trim()) headers[h.k.trim()] = h.v; // value kept verbatim, spaces included
  }
  if (Object.keys(headers).length) entry.headers = headers;
  if (p.extraBody.trim()) {
    const parsed = parseExtraBody(p.extraBody);
    // A non-object is left out rather than invented, so the server refuses it.
    if (parsed.ok) {
      if (parsed.value) entry.extra_body = parsed.value;
    } else if (lenient) {
      entry.extra_body = p.extraBody;
    } else if (parsed.reason === "json") {
      throw new SyntaxError(`extra_body of ${p.name} is not JSON`);
    }
  }
  if (p.allowInsecureHttp) entry.allow_insecure_http = true;
  if (p.placeholder) entry.placeholder = true;
  return entry;
}

/** One model row as its entry in the file, or null for a row that names no
 *  model or no provider yet. */
export function modelEntry(m: ModelRow): Record<string, unknown> | null {
  if (!m.id.trim() || !m.provider) return null;
  return {
    ...m.rest,
    ...(m.compatibility ? { compatibility: m.compatibility } : {}),
    id: m.id.trim(),
    provider: m.provider,
    ...(m.contextWindow ? { context_window: m.contextWindow } : {}),
    ...(m.maxTokens ? { max_tokens: m.maxTokens } : {}),
    ...(typeof m.vision === "boolean" ? { vision: m.vision } : {}),
  };
}

/**
 * The file a save sends: the form's fields over what each row was loaded with.
 *
 * Throws when an extra body does not parse — the caller checks first
 * (extraBodyProblem) and treats a throw as "still being typed".
 */
export function buildConfigFile(form: ModelConfigForm): Record<string, unknown> {
  const providers: Record<string, Record<string, unknown>> = {};
  for (const p of form.providers) {
    const entry = providerEntry(p);
    if (entry) providers[p.name.trim()] = entry;
  }
  return {
    ...form.rest,
    ...(form.defaultModel ? { default: form.defaultModel } : {}),
    ...(form.visionModel ? { vision_model: form.visionModel } : {}),
    providers,
    models: form.models.map(modelEntry).filter((entry) => entry !== null),
  };
}

/** The key values typed this visit, by variable name. They become env entries
 *  in the request, never fields in providers.json. */
export function buildConfigEnv(providers: readonly ProviderRow[]): Record<string, string> {
  const env: Record<string, string> = {};
  for (const p of providers) {
    const key = effectiveKeyEnv(p);
    if (key && p.keyValue.trim()) env[key] = p.keyValue.trim();
  }
  return env;
}

// ── How many things changed ──────────────────────────────────────────────────

/**
 * The identities of the model rows on screen, for the rows of the same file
 * read again (after a save, say). A file can hold two models of one name — one
 * name on two providers — and each row has an identity of its own, so each is
 * handed out once, in the rows' order. Sharing one, the two rows opened
 * together and counted as one, and a page just saved still said it had a
 * change that was not saved.
 */
export function modelIdentities(rows: readonly ModelRow[]): (id: string) => number | undefined {
  const left = new Map<string, number[]>();
  for (const row of rows) {
    const id = row.id.trim();
    const of = left.get(id);
    if (of) of.push(row.uid);
    else left.set(id, [row.uid]);
  }
  return (id) => left.get(id)?.shift();
}

/** A copy of the form to compare against later: what was saved. */
export function snapshotForm(form: ModelConfigForm): ModelConfigForm {
  return JSON.parse(JSON.stringify(form)) as ModelConfigForm;
}

function fieldsChanged(saved: Record<string, unknown>, now: Record<string, unknown>): number {
  let n = 0;
  for (const key of new Set([...Object.keys(saved), ...Object.keys(now)])) {
    if (JSON.stringify(saved[key]) !== JSON.stringify(now[key])) n += 1;
  }
  return n;
}

function rowsChanged<Row extends { uid: number }>(
  saved: readonly Row[],
  now: readonly Row[],
  entryOf: (row: Row) => Record<string, unknown> | null,
): number {
  const before = new Map(saved.map((row) => [row.uid, entryOf(row)]));
  let n = 0;
  for (const row of now) {
    const was = before.get(row.uid) ?? null;
    const is = entryOf(row);
    before.delete(row.uid);
    if (was && is) n += fieldsChanged(was, is);
    else if (was || is) n += 1; // a row added, or one emptied out
  }
  for (const was of before.values()) if (was) n += 1; // a row removed
  return n;
}

/**
 * How many things a save would change, for "3 changes not saved yet".
 *
 * A thing is one field of one row, a row added or removed, or one of the two
 * model choices. A provider's name counts as a field of its row, and a key
 * typed for it as one more.
 */
export function countChanges(saved: ModelConfigForm, now: ModelConfigForm): number {
  let n = 0;
  if (saved.defaultModel !== now.defaultModel) n += 1;
  if (saved.visionModel !== now.visionModel) n += 1;
  const provider = (p: ProviderRow) => {
    const entry = providerEntry(p, true);
    return entry && { ...entry, "(name)": p.name.trim(), "(key)": p.keyValue.trim() };
  };
  n += rowsChanged(saved.providers, now.providers, provider);
  n += rowsChanged(saved.models, now.models, modelEntry);
  return n;
}

// ── What a row shows of itself ───────────────────────────────────────────────

/** The host of a base URL, with its port when it has one: what tells two
 *  providers apart at a glance. The text as written when it is not a URL yet. */
export function providerHost(baseUrl: string): string {
  const text = baseUrl.trim();
  if (!text) return "";
  try {
    return new URL(text).host || text;
  } catch {
    return text;
  }
}

/** A token count the way model cards write it: 200K, 32K, 1M. A power of two
 *  is read in 1024s (32768 is 32K, not 33K) and a round thousand in 1000s
 *  (128000 is 128K, though 1024 happens to divide it). */
export function formatTokens(n: number | undefined): string {
  if (!n || n <= 0) return "";
  const powerOfTwo = (n & (n - 1)) === 0;
  const unit = powerOfTwo || (n % 1000 !== 0 && n % 1024 === 0) ? 1024 : 1000;
  const k = n / unit;
  if (k >= 1000) {
    const m = k / unit;
    return `${Number.isInteger(m) ? m : m.toFixed(1)}M`;
  }
  if (k >= 1) return `${Math.round(k)}K`;
  return String(n);
}

// ── Models that name other models ────────────────────────────────────────────

/** The fields of a model entry that name another model: the one its
 *  subagents run on, and the one that writes its follow-up suggestions. The
 *  form has no control for them, so they ride in the row's `rest`. */
export const MODEL_REFERENCES = ["subagent_model", "followup_model"] as const;
export type ModelReference = (typeof MODEL_REFERENCES)[number];

/**
 * Points every reference to the model `from` at `to` instead, or removes it
 * when `to` is "" — what the server makes of a name it cannot find, done here
 * so it can be said. Names compare as the server compares them, regardless of
 * case. Returns the rows that changed.
 */
export function retargetModelReferences(models: readonly ModelRow[], from: string, to: string): ModelRow[] {
  const name = from.trim().toLowerCase();
  if (!name) return [];
  const changed: ModelRow[] = [];
  for (const m of models) {
    for (const field of MODEL_REFERENCES) {
      const value = m.rest[field];
      if (typeof value !== "string" || value.trim().toLowerCase() !== name) continue;
      if (to) m.rest[field] = to;
      else delete m.rest[field];
      if (!changed.includes(m)) changed.push(m);
    }
  }
  return changed;
}

/** Why a model cannot be used as things stand, or null when nothing says so:
 *  its provider is not in the list, or the provider reads its key from a
 *  variable that is empty and no key has been typed. */
export function modelProblem(model: ModelRow, providers: readonly ProviderRow[]): "noProvider" | "noKey" | "placeholder" | null {
  const provider = providers.find((p) => p.name.trim() === model.provider);
  if (!provider) return "noProvider";
  if (provider.placeholder) return "placeholder";
  if (providerNeedsKey(provider)) return "noKey";
  return null;
}

/** The server found no key for this provider and none has been typed. A row
 *  not saved yet has no verdict from the server, so it is not judged; the
 *  installation's placeholder needs nothing, having nothing behind it. */
export function providerNeedsKey(p: ProviderRow): boolean {
  return p.saved && !p.configured && !p.placeholder && !p.keyValue.trim();
}

/**
 * The variable a key the server holds for this run only would be lost from
 * (board 65): a key is typed, or the server has one, and the environment it
 * was started with leaves the variable empty — so a restart finds nothing.
 * "" when that is not so, or not known. `fromEnvironment` is the server's
 * answer for the variable as it stands in the form.
 */
export function keyLostOnRestart(p: ProviderRow, fromEnvironment: boolean | undefined): string {
  const env = effectiveKeyEnv(p);
  if (!env || p.placeholder || fromEnvironment !== false) return "";
  const held = !!p.keyValue.trim() || (p.saved && p.configured && p.keyEnv.trim() === env);
  return held ? env : "";
}

/** A variable name as the server accepts one. */
export function isEnvName(name: string): boolean {
  return /^[A-Za-z_][A-Za-z0-9_]*$/.test(name);
}

function loopbackHost(host: string): boolean {
  const h = host.toLowerCase();
  return h === "localhost" || h === "127.0.0.1" || h === "::1" || h.endsWith(".localhost");
}

/** A private or link-local address written as such, as config/file.go reads
 *  one (Go's IsPrivate and IsLinkLocalUnicast): never a name. */
function privateHost(host: string): boolean {
  const v4 = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(host);
  if (v4) {
    const [a, b] = [Number(v4[1]), Number(v4[2])];
    return a === 10 || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168) || (a === 169 && b === 254);
  }
  const v6 = host.toLowerCase();
  return v6.includes(":") && (/^f[cd]/.test(v6) || /^fe[89ab]/.test(v6));
}

/**
 * Plain http to a host that is neither this machine nor a private address,
 * without the provider's explicit allowance: the server refuses to save it
 * (config/file.go, validateProvider), so the test says so before sending.
 */
export function insecureHttpRefused(p: Pick<ProviderRow, "baseUrl" | "allowInsecureHttp">): boolean {
  if (p.allowInsecureHttp) return false;
  let url: URL;
  try {
    url = new URL(p.baseUrl.trim());
  } catch {
    return false;
  }
  if (url.protocol !== "http:") return false;
  const host = url.hostname.replace(/^\[|\]$/g, "");
  return !loopbackHost(host) && !privateHost(host);
}

/** Where a model that a provider lists stands with the table of models. */
export type ListedModelState =
  /** Not in it: it can be added. */
  | { state: "new" }
  /** In it, on this provider. */
  | { state: "added" }
  /** Its name is in it, on another provider. The server knows a model by its
   *  name alone, whatever the provider and the letter case, and of two entries
   *  with one name the later replaces the earlier (config/file.go, merge):
   *  adding it here would take it from the provider it is used on. */
  | { state: "elsewhere"; provider: string }
  /** The provider has no name yet for a model to point to. */
  | { state: "unnamed" };

export function listedModelState(id: string, provider: ProviderRow, models: readonly ModelRow[]): ListedModelState {
  const name = id.trim().toLowerCase();
  const owner = provider.name.trim();
  const same = models.filter((m) => m.id.trim().toLowerCase() === name);
  // A row still without a provider is this model being filled in by hand.
  if (same.some((m) => !m.provider.trim() || m.provider.trim() === owner)) return { state: "added" };
  if (same.length) return { state: "elsewhere", provider: same[0].provider.trim() };
  return owner ? { state: "new" } : { state: "unnamed" };
}

/** The limits of a model added from a list that does not state them (user,
 *  2026-11-23): 1M of context and 64K of reply. */
export const ADDED_CONTEXT = 1_048_576;
export const ADDED_OUTPUT = 65_536;

export interface AddedLimits {
  contextWindow: number;
  maxTokens: number;
  /** Nobody stated the context: it is the default. */
  assumed: boolean;
}

/**
 * The limits a model from a provider's list is added with: what the list
 * states, the defaults where it states nothing.
 *
 * The reply is kept to what a conversation leaves free of the window when it is
 * compacted (agent/autocompact.go, autoCompactThreshold): the limit is sent
 * with every request as it is, and one the window has no room for is refused
 * by the provider once the conversation is long.
 */
export function addedLimits(stated: { contextWindow?: number; maxOutput?: number }): AddedLimits {
  const contextWindow = stated.contextWindow ?? ADDED_CONTEXT;
  const free = Math.max(16_384, Math.min(Math.floor(contextWindow / 10 / 1024) * 1024, ADDED_OUTPUT));
  const room = Math.max(1, Math.min(free, Math.floor(contextWindow / 2)));
  return { contextWindow, maxTokens: Math.min(stated.maxOutput ?? ADDED_OUTPUT, room), assumed: stated.contextWindow === undefined };
}

/** Whether a provider is an Ollama server, by its port or by what it is called.
 *  Its list has the models' names alone; each is asked about separately. */
export function looksLikeOllama(p: Pick<ProviderRow, "name" | "baseUrl">): boolean {
  if (/ollama/i.test(p.name)) return true;
  try {
    return new URL(p.baseUrl.trim()).port === "11434";
  } catch {
    return false;
  }
}

/** The model a test of this provider talks to: the default when it is one of
 *  the provider's, else its first. */
export function modelForProvider(p: ProviderRow, models: readonly ModelRow[], defaultModel: string): string {
  const mine = models.filter((m) => m.provider === p.name && m.id.trim());
  return (defaultModel && mine.some((m) => m.id === defaultModel) ? defaultModel : "") || mine[0]?.id || "";
}
