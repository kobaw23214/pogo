// Context categories from the authorized server snapshot. Memory indexes and
// retained read bodies are separate categories; available definitions are
// previewed on demand without adding them to the model's context.
import { gt } from "@/i18n";
import type { OverheadPart } from "@/api/types";

/** The categories that take room, in the fixed order of the bar and of the list. */
export const COUNTED = ["messages", "systemTools", "mcpTools", "systemPrompt", "skills", "memory", "memoryRead", "mcpInstructions"] as const;
export type CountedKey = (typeof COUNTED)[number];
export type RowKey = CountedKey | "reserve" | "free";
export type GroupKey = "systemTools" | "mcpTools" | "systemPrompt" | "memory" | "memoryRead" | "skills" | "mcpInstructions";
export type DeferredKey = "mcpTools" | "systemTools";

export interface BreakdownItem {
  name: string;
  tokens: number;
  /** Tools a server declares; absent for a file or a skill. */
  count?: number;
  detailId?: string;
  path?: string;
  description?: string;
  scope?: string;
  size?: string;
  status?: string;
}

export interface ContextBreakdownInput {
  /** The window compaction is measured against: the working window. */
  window: number;
  /** The model's own window, said beside the main numbers when it is not the same. */
  modelWindow?: number;
  tokens: Partial<Record<CountedKey, number>>;
  /** Kept back for automatic compaction; absent or 0 when not known. */
  reserve?: number;
  /** Declared, but loaded only when used: no room taken, no share. */
  deferred?: Partial<Record<DeferredKey, number>>;
  mcpServers?: BreakdownItem[];
  memoryFiles?: BreakdownItem[];
  memoryReadFiles?: BreakdownItem[];
  memoryTotal?: number;
  memoryOmitted?: number;
  memoryPreferences?: number;
  systemTools?: BreakdownItem[];
  systemParts?: BreakdownItem[];
  mcpInstructions?: BreakdownItem[];
  deferredItems?: Partial<Record<DeferredKey, BreakdownItem[]>>;
  skills?: BreakdownItem[];
  /** The total is an estimate (no measured reading yet). */
  estimated?: boolean;
}

export interface BreakdownRow {
  key: RowKey;
  tokens: number;
  /** Share of the window, 0–100. */
  pct: number;
  /** A category that opens onto its parts. */
  group?: { count: number; items: BreakdownItem[] };
}

export interface BreakdownView {
  window: number;
  /** The model's window when it differs from the one measured against; null otherwise. */
  modelWindow: number | null;
  used: number;
  usedPct: number;
  reserve: number;
  free: number;
  /** Counted rows that hold anything (messages always), then the reserve when known, then the free room. */
  rows: BreakdownRow[];
  deferred: { key: DeferredKey; tokens: number; items?: BreakdownItem[] }[];
  memoryTotal?: number;
  memoryOmitted?: number;
  memoryPreferences?: number;
  /** How far automatic compaction is: the free room, when the reserve is known; null when it is not. */
  untilCompact: number | null;
  estimated: boolean;
}

const share = (tokens: number, window: number) => (window > 0 ? (tokens / window) * 100 : 0);

export function contextBreakdown(input: ContextBreakdownInput): BreakdownView {
  const window = Math.max(0, input.window);
  const tokens = (key: CountedKey) => Math.max(0, Math.round(input.tokens[key] ?? 0));
  const used = COUNTED.reduce((sum, key) => sum + tokens(key), 0);
  const reserve = Math.max(0, Math.round(input.reserve ?? 0));
  const free = Math.max(0, window - used - reserve);
  const groups: Partial<Record<GroupKey, BreakdownItem[]>> = {
    systemTools: input.systemTools, mcpTools: input.mcpServers, systemPrompt: input.systemParts,
    memory: input.memoryFiles, memoryRead: input.memoryReadFiles, skills: input.skills, mcpInstructions: input.mcpInstructions,
  };
  const rows: BreakdownRow[] = [];
  for (const key of COUNTED) {
    const value = tokens(key);
    const items = groups[key as GroupKey] ?? [];
    const knownMemory = (key === "memory" || key === "memoryRead") && input.tokens.memoryRead !== undefined;
    if (!value && key !== "messages" && !items.length && !knownMemory) continue;
    const count = key === "mcpTools" ? items.reduce((n, item) => n + (item.count ?? 1), 0) : items.length;
    rows.push({ key, tokens: value, pct: share(value, window), ...(items.length ? { group: { count, items: [...items].sort((a, b) => b.tokens - a.tokens) } } : {}) });
  }
  if (reserve) rows.push({ key: "reserve", tokens: reserve, pct: share(reserve, window) });
  rows.push({ key: "free", tokens: free, pct: share(free, window) });
  const deferred = (["mcpTools", "systemTools"] as const)
    .map((key) => ({ key, tokens: Math.max(0, Math.round(input.deferred?.[key] ?? 0)), items: input.deferredItems?.[key] }))
    .filter((row) => row.tokens > 0);
  const modelWindow = input.modelWindow && input.modelWindow !== window ? input.modelWindow : null;
  return { window, modelWindow, used, usedPct: share(used, window), reserve, free, rows, deferred, memoryTotal: input.memoryTotal, memoryOmitted: input.memoryOmitted, memoryPreferences: input.memoryPreferences, untilCompact: reserve ? free : null, estimated: !!input.estimated };
}

/** Small entries stay in tokens so a nonempty file never appears as "0.0k". */
export function formatTokens(tokens: number): string {
  const n = Math.max(0, tokens);
  if (n >= 1_000_000) {
    const m = n / 1_000_000;
    return `${Number.isInteger(m) ? m : m.toFixed(1).replace(/\.0$/, "")}M`;
  }
  if (n < 1000) return String(Math.round(n));
  return `${(n / 1000).toFixed(1)}k`;
}

/** A window, or a room left, written without a trailing ".0": "200k", "190k", "1M"; "118.8k" stays. */
export function formatWindow(tokens: number): string {
  return formatTokens(tokens).replace(/\.0(?=[kM]$)/, "");
}

/** A row's share: one decimal; a share too small to write is "<0.1%". */
export function formatShare(pct: number): string {
  if (pct <= 0) return "0%";
  if (pct < 0.1) return "<0.1%";
  return `${pct.toFixed(1)}%`;
}

/** What a row is called. */
export function rowLabel(key: RowKey | DeferredKey, deferred = false): string {
  return gt(deferred ? `contextBreakdown.deferred.${key}` : `contextBreakdown.rows.${key}`);
}

/**
 * The bar in words, for a screen reader: each segment and its share, whole
 * percents, in the bar's order ("消息 71%，系统工具 2%，…，剩余空间 19%").
 */
export function barSentence(view: BreakdownView): string {
  const parts = view.rows.map((row) => gt("contextBreakdown.share", { name: rowLabel(row.key), pct: row.pct > 0 && row.pct < 1 ? "<1" : String(Math.round(row.pct)) }));
  return parts.join(gt("contextBreakdown.listSeparator"));
}

/**
 * The breakdown from what a session carries today: the measured (or
 * estimated) size of the latest request, the window, and the server's own
 * itemization of the fixed part of every request. Whatever is not fixed is
 * the conversation.
 */
export function breakdownFromSession(session: { used: number; window: number; overhead: number; parts?: readonly OverheadPart[]; estimated?: boolean }): ContextBreakdownInput {
  const parts = session.parts ?? [];
  const sum = (kind: OverheadPart["kind"]) => parts.filter((part) => part.kind === kind).reduce((n, part) => n + Math.max(0, part.tokens), 0);
  const itemized = parts.reduce((n, part) => n + Math.max(0, part.tokens), 0);
  // The fixed part is the server's figure; its parts say how it divides. A
  // figure without parts is all system prompt and tools, which cannot be told
  // apart here: it is counted as the system prompt.
  const fixed = Math.min(Math.max(0, session.used), Math.max(session.overhead, itemized));
  // The system prompt's own sections have keys (agent.PromptPart*): the
  // memory, the skills' list and what is said about MCP tools loaded on demand
  // are categories of their own.
  const section = (...keys: string[]) => parts.filter((part) => part.kind === "prompt" && keys.includes(part.name)).reduce((n, part) => n + Math.max(0, part.tokens), 0);
  const memory = section("memory"), skillList = section("skills"), mcpWords = section("mcp_deferred");
  const tokens: Partial<Record<CountedKey, number>> = parts.length
    ? {
        systemPrompt: sum("prompt") - memory - skillList - mcpWords + Math.max(0, fixed - itemized),
        systemTools: sum("tool"),
        skills: skillList + sum("skill_tools"),
        mcpTools: sum("mcp"),
        memory,
        mcpInstructions: mcpWords,
      }
    : { systemPrompt: fixed };
  tokens.messages = Math.max(0, session.used - fixed);
  const mcpServers = parts.filter((part) => part.kind === "mcp").map((part) => ({ name: part.name, tokens: part.tokens, count: part.count ?? 1 }));
  const skills = parts.filter((part) => part.kind === "skill_tools").map((part) => ({ name: part.name, tokens: part.tokens }));
  return { window: session.window, tokens, mcpServers, skills, estimated: session.estimated };
}

/**
 * What GET /api/sessions/{sid}/context answers (core-context's handover,
 * "怎么接"): the window compaction works in and the model's, the request's
 * size, a category at a time in the bar's order, what is loaded on demand,
 * the MCP servers, the memory files and the skills. Computed while the
 * conversation is idle: 409 while a run has not been measured yet, `stale`
 * when the figures are the last run's.
 */
export interface ContextItemWire {
  name: string;
  tokens: number;
  count?: number;
  on_demand_tokens?: number;
  on_demand_count?: number;
  detail_id?: string;
  scope?: string;
  size?: string;
  path?: string;
  description?: string;
  status?: string;
}

export interface ContextDetail {
  title: string;
  kind: string;
  content: string;
  path?: string;
  description?: string;
}

export interface ContextBreakdownWire {
  model_window?: number;
  working_window?: number;
  compact_at?: number;
  used: number;
  to_compact?: number;
  measured?: boolean;
  stale?: boolean;
  categories: { key: string; tokens: number; count?: number }[];
  on_demand?: { key: string; tokens: number; count?: number }[];
  mcp_servers?: ContextItemWire[];
  memory?: ContextItemWire[];
  memory_read?: ContextItemWire[];
  memory_total?: number;
  memory_omitted?: number;
  memory_preferences?: number;
  skills?: ContextItemWire[];
  builtin_tools?: ContextItemWire[];
  system_parts?: ContextItemWire[];
  deferred_tools?: ContextItemWire[];
}

const viewItem = (item: ContextItemWire): BreakdownItem => ({
  name: item.name, tokens: item.tokens, count: item.count, detailId: item.detail_id,
  scope: item.scope, size: item.size, path: item.path, description: item.description, status: item.status,
});

// The server's categories, as the panel names them: the conversation's own
// state is part of the messages, the Agent's instructions part of the system
// prompt (the user asked for Claude Code's nine).
const WIRE_KEY: Record<string, CountedKey | "reserve" | "free"> = {
  messages: "messages", state: "messages", system_prompt: "systemPrompt", instructions: "systemPrompt", memory: "memory", memory_read: "memoryRead", skills: "skills",
  builtin_tools: "systemTools", mcp_tools: "mcpTools", mcp_instructions: "mcpInstructions", compact_reserve: "reserve", free: "free",
};

/** The server's breakdown, for the panel. A category this build does not know is counted with the system prompt. */
export function breakdownFromWire(wire: ContextBreakdownWire): ContextBreakdownInput {
  const tokens: Partial<Record<CountedKey, number>> = {};
  let reserve = 0;
  for (const category of wire.categories ?? []) {
    const key = WIRE_KEY[category.key] ?? "systemPrompt";
    if (key === "free") continue;
    if (key === "reserve") reserve += Math.max(0, category.tokens);
    else tokens[key] = (tokens[key] ?? 0) + Math.max(0, category.tokens);
  }
  const onDemand = (key: string) => (wire.on_demand ?? []).filter((row) => row.key === key).reduce((n, row) => n + Math.max(0, row.tokens), 0);
  const working = wire.working_window || wire.model_window || 0;
  return {
    window: Math.max(working, wire.used),
    modelWindow: wire.model_window,
    tokens,
    reserve: wire.compact_at ? reserve : 0,
    deferred: { mcpTools: onDemand("mcp_tools"), systemTools: onDemand("builtin_tools") },
    mcpServers: (wire.mcp_servers ?? []).filter((server) => server.tokens > 0 || server.count).map(viewItem),
    memoryFiles: (wire.memory ?? []).map(viewItem),
    memoryReadFiles: (wire.memory_read ?? []).map(viewItem),
    memoryTotal: wire.memory_total,
    memoryOmitted: wire.memory_omitted,
    memoryPreferences: wire.memory_preferences,
    skills: (wire.skills ?? []).map(viewItem),
    systemTools: (wire.builtin_tools ?? []).map(viewItem),
    systemParts: (wire.system_parts ?? []).filter((part) => !["memory", "skills", "skill_tools", "mcp_deferred"].includes(part.name)).map(viewItem),
    mcpInstructions: (wire.system_parts ?? []).filter((part) => part.name === "mcp_deferred").map(viewItem),
    deferredItems: {
      systemTools: (wire.deferred_tools ?? []).map((item) => ({ ...viewItem(item), status: "on_demand" })),
      mcpTools: (wire.mcp_servers ?? []).filter((server) => server.on_demand_count).map((server) => ({ ...viewItem(server), tokens: server.on_demand_tokens ?? 0, count: server.on_demand_count, status: "on_demand" })),
    },
    estimated: wire.measured === false,
  };
}

/**
 * The numbers of the panel the user pointed at (Claude Code's, 11-14): 77% of
 * a million, 134 MCP tools on four servers, one memory file, three skills,
 * 190k left before automatic compaction. For the tests and the walk, until the
 * server's breakdown is there to show.
 */
export function sampleBreakdown(): ContextBreakdownInput {
  return {
    window: 1_000_000,
    tokens: { messages: 721_300, systemTools: 18_400, mcpTools: 21_600, systemPrompt: 6_200, skills: 3_100, memory: 1_400, mcpInstructions: 700 },
    reserve: 37_300,
    deferred: { mcpTools: 48_900, systemTools: 9_800 },
    mcpServers: [
      { name: "github", count: 41, tokens: 8_900 },
      { name: "linear", count: 27, tokens: 5_100 },
      { name: "figma", count: 38, tokens: 4_600 },
      { name: "slack", count: 28, tokens: 3_000 },
    ],
    memoryFiles: [{ name: "MEMORY.md", tokens: 1_400 }],
    skills: [
      { name: "office-docs", tokens: 1_200 },
      { name: "code-tour", tokens: 1_000 },
      { name: "web-search", tokens: 900 },
    ],
  };
}
