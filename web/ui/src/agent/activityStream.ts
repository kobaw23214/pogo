import { ref, type Ref } from "vue";
import { authHeaders } from "@/api/client";
import { watchTabAway } from "./sessionStream";

/**
 * What a nudge says happened, and where. It never carries content.
 * kind "room": something in one of the account's rooms. kind "session": one of
 * the account's own conversations started or stopped running or waiting, in
 * any tab (what: "run").
 */
export interface ActivityNudge {
  kind: "room" | "session" | string;
  what: "line" | "run" | "request" | "answer" | "removed" | "renamed" | string;
  room_id?: string;
  session_id?: string;
  /** Of a Web service of the account's (web/activity_stream.go). */
  unit_id?: string;
}

/** How long a connected page may go without polling, as a backstop. */
export const ACTIVITY_POLL_WHEN_PUSHED_MS = 30_000;

/**
 * Splits one server-sent event into its name and data. Comments (the
 * server's keep-alive) and malformed chunks give null.
 */
export function parseActivityEvent(chunk: string): { event: string; data: string } | null {
  let event = "message";
  const data: string[] = [];
  for (const line of chunk.split("\n")) {
    if (!line || line.startsWith(":")) continue;
    const colon = line.indexOf(":");
    const field = colon < 0 ? line : line.slice(0, colon);
    const value = colon < 0 ? "" : line.slice(colon + 1).replace(/^ /, "");
    if (field === "event") event = value;
    else if (field === "data") data.push(value);
  }
  return data.length ? { event, data: data.join("\n") } : null;
}

/**
 * The account's activity stream (GET /api/me/events): a nudge whenever
 * something happens in one of its rooms, or one of its own conversations
 * starts or stops running, so the page can ask the usual endpoints at once
 * instead of on its next poll. It reconnects with backoff;
 * `connected` says whether the page may slow its poll. A server without rooms
 * answers 404 and the stream gives up for the page's lifetime. A tab out of
 * sight lets go of the stream (watchTabAway) and opens it again when shown;
 * pages refresh on their own when they come back into view.
 */
export function startActivityStream(onNudge: (n: ActivityNudge) => void): { connected: Ref<boolean>; stop: () => void } {
  const connected = ref(false);
  let stopped = false;
  let controller: AbortController | null = null;
  let delay = 2_000;
  let away = false;
  let wake: (() => void) | null = null;
  const stopWatchingTab = watchTabAway({
    away() {
      away = true;
      controller?.abort();
    },
    back() {
      away = false;
      delay = 2_000;
      wake?.();
    },
  });
  async function run() {
    while (!stopped) {
      if (away) {
        await new Promise<void>((resolve) => { wake = resolve; });
        wake = null;
        continue;
      }
      controller = new AbortController();
      try {
        const res = await fetch("/api/me/events", { headers: authHeaders(), signal: controller.signal });
        if (res.status === 404 || res.status === 401 || res.status === 403) break;
        if (!res.ok || !res.body) throw new Error(`HTTP ${res.status}`);
        const reader = res.body.getReader();
        const decoder = new TextDecoder();
        let buf = "";
        for (;;) {
          const { value, done } = await reader.read();
          if (done) break;
          buf += decoder.decode(value, { stream: true });
          let cut: number;
          while ((cut = buf.indexOf("\n\n")) >= 0) {
            const ev = parseActivityEvent(buf.slice(0, cut));
            buf = buf.slice(cut + 2);
            if (ev?.event === "ready") {
              connected.value = true;
              delay = 2_000;
            } else if (ev?.event === "nudge") {
              try {
                onNudge(JSON.parse(ev.data) as ActivityNudge);
              } catch {
                // A nudge only says "go and look"; a garbled one is dropped.
              }
            }
          }
        }
      } catch {
        // Reconnect below.
      }
      connected.value = false;
      if (stopped) break;
      if (away) continue;
      await new Promise((resolve) => setTimeout(resolve, delay));
      delay = Math.min(delay * 2, 30_000);
    }
    connected.value = false;
  }
  void run();
  return {
    connected,
    stop() {
      stopped = true;
      controller?.abort();
      connected.value = false;
      stopWatchingTab();
      wake?.();
    },
  };
}
