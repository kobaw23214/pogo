import { shallowRef, type ShallowRef } from "vue";
import { webUnitsApi, type KeptAsk, type UnitRequest } from "@/api/webUnits";

// What an Agent asked for in a conversation while nobody could be asked
// (webunit/asked.go), and the versions it proposed then: they wait for the
// owner, who decides in the service's panel or, back in that conversation,
// above its composer (board 54, 60（二）H). One list per conversation, read
// once for every place that shows it: the line after the step that asked,
// and the cards above the composer.

export interface KeptVersion extends UnitRequest { service_id: string; name: string }

export interface KeptList {
  asks: ShallowRef<KeptAsk[]>;
  versions: ShallowRef<KeptVersion[]>;
  /** Read again; a read under way, or one a moment ago, is the read. `force` reads anyway. */
  load(force?: boolean): Promise<void>;
}

const lists = new Map<string, KeptList & { at: number; reading?: Promise<void> }>();
/** How soon the same list is read again without being forced. */
const FRESH_MS = 2000;

export function keptList(session: string): KeptList {
  const known = lists.get(session);
  if (known) return known;
  const list: KeptList & { at: number; reading?: Promise<void> } = {
    asks: shallowRef([]), versions: shallowRef([]), at: 0,
    async load(force = false) {
      if (list.reading) return list.reading;
      if (!force && Date.now() - list.at < FRESH_MS) return;
      list.reading = (async () => {
        try {
          const answer = await webUnitsApi.sessionAsks(session);
          list.asks.value = Array.isArray(answer.asks) ? answer.asks : [];
          list.versions.value = (Array.isArray(answer.requests) ? answer.requests : []).filter((one): one is KeptVersion => !!one.service_id);
          list.at = Date.now();
        } catch { /* What was read before stands; the next read tries again. */ } finally {
          list.reading = undefined;
        }
      })();
      return list.reading;
    },
  };
  lists.set(session, list);
  return list;
}

/** A kept one by the request ID its step was told: an ask (`wa_…`) or a version (`wr_…`). */
export function keptOf(list: KeptList, id: string): { ask?: KeptAsk; version?: KeptVersion } {
  if (id.startsWith("wa_")) {
    const ask = list.asks.value.find(one => one.id === id);
    return ask ? { ask } : {};
  }
  const version = list.versions.value.find(one => one.id === id);
  return version ? { version } : {};
}

/** What still waits for the owner, newest first: what the composer shows. */
export function stillWaiting(list: KeptList): ({ ask: KeptAsk } | { version: KeptVersion })[] {
  const waiting = [
    ...list.asks.value.filter(one => one.state === "pending" || one.state === "stale").map(ask => ({ ask, at: ask.created_at })),
    ...list.versions.value.filter(one => one.state === "pending").map(version => ({ version, at: version.created_at })),
  ];
  return waiting.sort((a, b) => Date.parse(b.at) - Date.parse(a.at)).map(({ at: _, ...one }) => one);
}

/** For tests: forget every list. */
export function forgetKeptLists() {
  lists.clear();
}
