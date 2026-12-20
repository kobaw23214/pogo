import type { Block } from "@/api/types";
import { composerDisplayText } from "../composerParts";
import { typedUserText } from "../composerTokens";
import type { Exchange } from "../exchanges";
import { blocksComposerParts } from "../orderedInput";
import { isRailQuestion } from "../railContent";
import type { UserItem } from "../timeline";
import type { DiveLine } from "./dialogue";

function userText(user: UserItem) {
  // Restore labels for attachments and typed invocations for expanded skills.
  // Earlier transcripts kept images and files separately from the question.
  const blocks: Block[] = user.orderedContent ?? [
    ...(user.images ?? []).map(image_ref => ({ type: "image" as const, image_ref })),
    ...(user.files ?? []).map(f => ({ type: "file" as const, file_path: f.path, file_name: f.name })),
    { type: "text", text: user.text },
  ];
  const visible = blocks.map(b => b.type === "text" && !b.input_element ? { ...b, text: typedUserText(b.text) } : b);
  return composerDisplayText(blocksComposerParts(visible)).trim();
}

// Take a display-only snapshot before any new Dive sends. Negative IDs never
// overlap with prompts, drafts or run receipts in the live dialogue.
export function diveHistory(exchanges: readonly Exchange[]): DiveLine[] {
  const rows: DiveLine[] = [];
  function add(role: DiveLine["role"], text: string, ts?: number, call?: DiveLine["call"]) {
    if (text.trim()) rows.push({ id: -rows.length - 1, role, text, ts, call });
  }
  for (const ex of exchanges) {
    if (ex.compaction || ex.user?.local?.pending) continue;
    if (ex.user && !ex.user.retry && !isRailQuestion(ex.user)) continue;
    if (ex.user && !ex.user.retry) add("user", userText(ex.user), ex.user.ts);
    for (const edit of ex.steering ?? []) {
      if (!edit.local?.pending && isRailQuestion(edit)) add("user", userText(edit), edit.ts);
    }
    const reply = ex.answer;
    if (ex.finished && reply && !reply.streaming && !reply.calls.length && !reply.incoming?.length) {
      add("assistant", reply.text, ex.endedAt ?? reply.ts, reply.call);
    }
  }
  return rows;
}
