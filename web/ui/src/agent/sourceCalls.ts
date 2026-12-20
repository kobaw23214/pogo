import type { InjectionKey } from "vue";
import type { CiteSource } from "@/api/types";
import type { TimelineCall } from "./timeline";
import { resolveToolIdentity, type ToolIdentityCatalog } from "./toolIdentity";

/**
 * The call behind a source, for saying what it read.
 *
 * A source the host stamps for a tool it has no special words for (agent/
 * source.go, SourceTool) is titled with the tool's name alone, so the list
 * under an answer read "session_read · 工具输出" five times over — the same
 * five rows the steps above call "读取会话 20261118T…". The call is in the
 * conversation, found by the source's call id; its row says it in the words
 * its tool row uses (resolveToolIdentity), with the target it was given.
 */
export type SourceCallLookup = (callId: string) => Pick<TimelineCall, "name" | "args"> | undefined;

export const sourceCallKey: InjectionKey<SourceCallLookup> = Symbol("sourceCall");

/** Every call of these turns, by id. */
export function callsById(turns: Iterable<{ calls?: TimelineCall[] }>): Map<string, TimelineCall> {
  const out = new Map<string, TimelineCall>();
  for (const turn of turns) {
    for (const call of turn.calls ?? []) {
      if (call.callId) out.set(call.callId, call);
    }
  }
  return out;
}

/**
 * The words for a source whose stamp is only its tool's name: the tool row's
 * verb and target, "读取会话 20261118T154955Z-ead5". Undefined when the stamp
 * already says more than the tool's name, or the call has no target to name.
 */
export function sourceCallTitle(src: CiteSource, lookup: SourceCallLookup | undefined, catalog?: ToolIdentityCatalog): string | undefined {
  if (!lookup || !src.call_id || (src.type !== "tool" && src.type !== "mcp_tool")) return undefined;
  const call = lookup(src.call_id);
  if (!call) return undefined;
  const title = src.title.trim();
  // A host-written title ("已保存的工具结果 · …", "server/tool") already
  // names what it was; only a bare tool name, or none, is replaced.
  if (src.type === "tool" && title && title !== call.name) return undefined;
  const identity = resolveToolIdentity(call.name, call.args, undefined, catalog);
  const target = identity.target?.trim();
  if (!target) return undefined;
  const verb = (identity.verb ?? identity.name).trim();
  return verb ? `${verb} ${target}` : target;
}
