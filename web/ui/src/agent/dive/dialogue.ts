import { computed, shallowRef, watch } from "vue";
import type { CallStats, RunInfo } from "@/api/types";
import type { PageStateApi } from "../page/usePageState";

export type DiveLine = {
  id: number;
  role: "user" | "assistant";
  text: string;
  partial?: boolean;
  discussion?: boolean;
  failed?: boolean;
  ts?: number;
  call?: CallStats;
};

type Stream = Pick<PageStateApi["stream"], "live" | "liveVersion" | "messages" | "run" | "endedRunId">;

// Only this page's accepted desktop sends join the dialogue. Never infer the
// answer from the newest assistant message, e.g. during a session switch.
export function useDiveDialogue(stream: Stream, onAnswer?: (prompt: number, text: string, failed?: boolean) => void,
  onDraft?: (prompt: number, text: string) => void,
  terminalText?: (run: RunInfo) => string) {
  const rows = shallowRef<DiveLine[]>([]);
  const pending = shallowRef<DiveLine>();
  let next = 0;
  const runs = new Map<string, { prompt: number; answer?: number; draft?: string }>();

  function clear() {
    rows.value = [];
    pending.value = undefined;
    runs.clear();
  }

  function preview(text: string) {
    pending.value = text ? { id: pending.value?.id ?? ++next, role: "user", text, partial: true } : undefined;
  }

  function put(line: DiveLine) {
    const current = rows.value.find(r => r.id === line.id);
    if (current?.text === line.text && current.partial === line.partial && current.failed === line.failed) return;
    if (!line.partial) line.ts ??= Date.now();
    if (current) {
      rows.value = rows.value.map(r => r === current ? line : r);
      return;
    }
    rows.value = [...rows.value, line];
  }

  function say(text: string) {
    const id = pending.value?.id ?? ++next;
    preview("");
    if (text) put({ id, role: "user", text });
    return id;
  }

  function localReply(text: string) {
    put({id: ++next, role: "assistant", text});
  }

  // A conversation response is anchored to its own question. It never
  // registers a desktop run or consumes a desktop completion callback.
  function discussion() {
    const id = ++next;
    let closed = false;
    function update(text: string, partial = true, failed = false) {
      if (closed) return;
      closed = !partial;
      put({ id, role: "assistant", text, partial, discussion: true, failed });
    }
    update("");
    return update;
  }

  // Failures are local status lines. Never put error bodies in a bubble
  // or replace a committed answer with an unrelated terminal notice.
  function failure(prompt: number, text: string, draftId?: number) {
    if (!rows.value.some(row => row.id === prompt && row.role === "user")) return;
    put({ id: draftId ?? ++next, role: "assistant", text, failed: true });
    onAnswer?.(prompt, text, true);
  }

  function sync(readMessages: boolean) {
    if (!runs.size) return;
    const live = stream.live.value;
    const settled = new Map<string, Pick<DiveLine, "text" | "ts" | "call">>();
    // Never rescan the whole transcript for a token or a thinking delta.
    const messages = readMessages ? stream.messages.value : [];
    for (let i = messages.length - 1; i >= 0; --i) {
      const m = messages[i];
      if (!m.run_id || !runs.has(m.run_id) || settled.has(m.run_id) || m.role !== "assistant" ||
          m.content.some(b => b.type === "tool_use" || b.type === "tool_result")) continue;
      const text = m.content.flatMap(b => b.type === "text" ? [b.text] : []).join("").trim();
      if (text) settled.set(m.run_id, { text, ts: m.ts, call: m.call });
      if (settled.size === runs.size) break;
    }
    for (const [run, pair] of runs) {
      const record = settled.get(run);
      const body = record?.text;
      if (readMessages && !body && stream.endedRunId?.value === run && !stream.run.value.active) {
        const error = terminalText?.(stream.run.value);
        if (error) {
          runs.delete(run);
          failure(pair.prompt, error, pair.answer);
          continue;
        }
      }
      const streaming = live.active && live.run_id === run && !live.incoming?.length && !live.pending_tools?.length;
      const text = body || pair.draft || (streaming && live.text?.trim());
      if (text) {
        pair.answer ??= ++next;
        put({ id: pair.answer, role: "assistant", text, partial: !body, ts: record?.ts, call: record?.call });
        if (!body) onDraft?.(pair.prompt, text);
      } else if (pair.answer && rows.value.some(r => r.id === pair.answer && r.partial)) {
        onDraft?.(pair.prompt, "");
        rows.value = rows.value.filter(r => r.id !== pair.answer);
      }
      if (body || !rows.value.some(r => r.id === pair.prompt)) runs.delete(run);
      if (body) onAnswer?.(pair.prompt, body);
    }
  }

  // The receipt may arrive after the stream has already delivered the final
  // text or the PC has stopped. Match the original row even in those cases.
  function accept(prompt: number, run: string) {
    if (!run || !rows.value.some(r => r.id === prompt && r.role === "user")) return;
    runs.set(run, { prompt });
    sync(true);
  }
  function draft(run: string, text: string) {
    const pair = runs.get(run);
    if (!pair || pair.draft === text) return;
    pair.draft = text;
    sync(false);
  }
  watch([stream.messages, () => stream.endedRunId?.value], () => sync(true));
  watch(stream.liveVersion, () => sync(false));
  const lines = computed(() => pending.value ? [...rows.value, pending.value] : rows.value);
  return { lines, draft, preview, say, localReply, accept, discussion, clear, failure };
}
