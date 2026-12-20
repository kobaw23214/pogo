// The changes tab, by round (ui-details 25). A round is one message of the
// user's and everything the Agent did in answer to it: that is the unit a
// person thinks in ("这一轮改了 2 个文件") and the unit that can be taken back
// (a checkpoint is kept before each message). The Agent's own steps within a
// round are folded together: a file edited in three steps is one row.
import { collectChanges, type FileChange } from "./changes";
import type { TimelineItem } from "./timeline";
import type { DiffLine } from "./displayDiff";

/** A round's change to one file, as its preview shows it first (first-use list #18): one difference per step. */
export interface FileChangeView {
  chunks: DiffLine[][];
  added: number;
  removed: number;
  /** Changes when the file is opened from a round's card again. */
  key: string;
  /** The file as the conversation names it: what a comment on one of these lines says (parity list #5). */
  path: string;
  /** The user message that began the round: taking the file back returns it to before that message. */
  round: string;
  /** The round's words, to say which round; empty for the latest. */
  ask: string;
  /** A frozen review exists for this turn. Older tool receipts can still be read. */
  recorded?: boolean;
  undone?: boolean;
}

export interface RoundChanges {
  /** The user message that began the round; null for work before any message. */
  userId: string | null;
  /** That message's words, for the heading of an earlier round. */
  ask: string;
  /** The user message records that this round's file changes were taken back. */
  undone: boolean;
  restorable?: boolean;
  recordedCount?: number;
  recordedPartial?: boolean;
  files: FileChange[];
  /** The round the conversation is in now: the one "undo" takes back. */
  latest: boolean;
}

/** Folds one round's steps into one row per file. */
function merge(items: TimelineItem[]): FileChange[] {
  const byPath = new Map<string, FileChange>();
  for (const group of collectChanges(items)) {
    for (const file of group.files) {
      const row = byPath.get(file.path);
      if (!row) { byPath.set(file.path, { ...file, calls: [...file.calls] }); continue; }
      // Created at any step of the round, it did not exist before the round.
      if (file.status === "added") row.status = "added";
      row.added += file.added;
      row.removed += file.removed;
      row.calls.push(...file.calls);
    }
  }
  return [...byPath.values()];
}

/** The rounds that changed files, oldest first. The latest round is marked even when nothing follows it. */
export function collectRounds(items: readonly TimelineItem[]): RoundChanges[] {
  const rounds: (Omit<RoundChanges, "files" | "latest"> & { items: TimelineItem[] })[] = [];
  let current: (typeof rounds)[number] = { userId: null, ask: "", undone: false, items: [] };
  let lastUser: string | null = null;
  for (const item of items) {
    if (item.kind === "user") {
      rounds.push(current);
      current = {
        userId: item.id, ask: item.text ?? "", undone: !!item.undone, restorable: item.restorable,
        recordedCount: item.turnChangeCount, recordedPartial: item.turnChangePartial, items: [],
      };
      lastUser = item.id;
    } else current.items.push(item);
  }
  rounds.push(current);
  return rounds
    .map(({items, ...round}) => ({ ...round, files: merge(items), latest: round.userId === lastUser }))
    .filter((round) => round.recordedPartial || (round.recordedCount ?? round.files.length) > 0);
}
