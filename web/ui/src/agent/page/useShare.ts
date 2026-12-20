import { ref } from "vue";
import { describeSource, numberCitations, rewriteCitations } from "@/agent/cite";
import type { Exchange } from "@/agent/exchanges";
import { api, sessionExportMarkdownURL } from "@/api/client";
import type { CiteSource } from "@/api/types";
import type { PageStateApi } from "./usePageState";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "current" | "showFlash" | "t" | "canUse" | "unsupported">;

// Copying and sharing an exchange: its answer text, the work as Markdown, the share link.
export function useShare(page: Needs) {
  const {
    current, showFlash, t, canUse, unsupported
  } = page;

  // ── Shared answers ──────────────────────────────────────────────────────────
  // The exchange's action row: one pair of buttons per question, shown once the
  // run has settled — copy takes the whole reply's markdown (every turn's text,
  // what the model wrote, not the rendered HTML), share snapshots that same
  // question+answer onto a public page and shows the link. The dialog owns
  // revocation — it stays open until closed, which is the commitment moment, and
  // its "stop sharing" is the only revocation UI.
  const shareOpen = ref(false);
  const shareLink = ref<{ id: string; url: string } | null>(null);
  const sharingBusy = ref(false);
  const copiedExchange = ref<string | null>(null);
  let copiedExTimer: ReturnType<typeof setTimeout> | undefined;

  // exchangeAnswerText is the whole reply to the exchange's question, in turn
  // order — the same span the server snapshots for a share, so copy and share
  // can never disagree about what "the answer" was.
  function exchangeAnswerText(ex: Exchange): string {
    return ex.turns
      .map((t) => t.text.trim())
      .filter((t) => t !== "")
      .join("\n\n");
  }

  // exchangeWorkMarkdown renders the whole exchange as a document: the
  // question, every turn's thinking and tool traffic, then the reply. The
  // copy button's contract is "everything this question produced" — an answer
  // without the commands it rested on answers nothing later. Four-backtick
  // fences so a tool dump containing ``` cannot eat the sections around it
  // (the same rule the server-side export in sessionmd.go follows).
  function exchangeWorkMarkdown(ex: Exchange, answer: string): string {
    const out: string[] = [];
    const q = ex.user?.text.trim();
    if (q) out.push(`## Q\n\n${q}`);
    const work: string[] = [];
    for (const turn of ex.turns) {
      const th = turn.thinking.trim();
      if (th) work.push(`**Thinking**\n\n${"````"}text\n${th}\n${"````"}`);
      for (const call of turn.calls) {
        const args = call.args as { command?: unknown; path?: unknown } | null;
        if (call.name === "bash" && args && typeof args.command === "string") {
          const err = call.result?.is_error ? " (error)" : "";
          const parts = [`**bash${err}**\n\n${"````"}bash\n$ ${args.command}`];
          const output = call.result?.text ?? call.liveOutput ?? "";
          if (output.trim()) parts.push(output.trim());
          parts.push("````");
          work.push(parts.join("\n"));
        } else {
          const err = call.result?.is_error ? " (error)" : "";
          const path = args && typeof args.path === "string" ? args.path : "";
          const where = path ? ` \`${path}\`` : "";
          const parts = [`**${call.name}${err}**${where}`];
          const argsText = JSON.stringify(call.args ?? {}, null, 2);
          if (argsText !== "{}") parts.push(`${"````"}json\n${argsText}\n${"````"}`);
          const output = (call.result?.text ?? "").trim();
          if (output) parts.push(`${"````"}text\n${output}\n${"````"}`);
          work.push(parts.join("\n\n"));
        }
      }
    }
    if (work.length) out.push(`## Work\n\n${work.join("\n\n")}`);
    if (answer.trim()) out.push(`## Answer\n\n${answer.trim()}`);
    return out.join("\n\n");
  }

  // The exchange action row's download: the server's export.md is the whole
  // live branch (envelope, every message and block, per-turn stats, totals) —
  // the same document the sidebar ⋮ menu hands out, one click closer.
  function downloadCurrentMarkdown() {
    const sid = current.value;
    if (!sid) return;
    const a = document.createElement("a");
    a.href = sessionExportMarkdownURL(sid);
    a.download = "";
    document.body.appendChild(a);
    a.click();
    a.remove();
  }

  // `answerOnly` copies the reply alone, with its references: what ⌘⇧C means
  // by "the last answer" (ui-details 24). The copy button keeps the whole document.
  async function copyExchange(ex: Exchange, opts: { answerOnly?: boolean } = {}): Promise<boolean> {
    try {
      const answerOnly = !!opts.answerOnly && !!ex.answer;
      let text = answerOnly ? ex.answer!.text.trim() : exchangeAnswerText(ex);
      // The exchange's stamps, deduped by label across turns: copy numbering is
      // per document (the joined text), so the pasted artifact agrees with
      // itself even where two turns reused a number on screen. Anchors degrade
      // to bare display numbers before the document is assembled.
      const sources = new Map<string, CiteSource>();
      for (const turn of answerOnly ? [ex.answer!] : ex.turns) {
        for (const s of turn.sources ?? []) if (!sources.has(s.label)) sources.set(s.label, s);
      }
      let refs = "";
      if (sources.size > 0) {
        const { nums } = numberCitations(text, new Set(sources.keys()));
        const used = [...nums.entries()].sort((a, b) => a[1] - b[1]);
        refs = used
          .map(([label, n]) => {
            const s = sources.get(label);
            return s ? `[${n}] ${describeSource(s)}` : `[${n}] ${label}`;
          })
          .join("\n");
        text = rewriteCitations(text, nums);
      }
      // The full document, not the answer alone: question, every turn's
      // thinking and tool traffic, then the reply.
      const doc = answerOnly ? text : exchangeWorkMarkdown(ex, text);
      let plain = doc;
      let md = doc;
      if (refs) {
        plain = `${doc}\n\n${refs}`;
        md = `${doc}\n\n## References\n\n${refs.replace(/^/gm, "- ")}`;
      }
      // Both flavors at once where the clipboard allows it: plain text for chat
      // boxes, markdown for editors. The anchors degrade to bare display
      // numbers in both, with the evidence list appended. A browser that
      // refuses the multi-format write still gets the markdown text.
      let done = false;
      if (typeof ClipboardItem !== "undefined" && navigator.clipboard.write) {
        try {
          await navigator.clipboard.write([
            new ClipboardItem({
              "text/plain": new Blob([plain], { type: "text/plain" }),
              "text/markdown": new Blob([md], { type: "text/markdown" }),
            }),
          ]);
          done = true;
        } catch {
          done = false;
        }
      }
      if (!done) await navigator.clipboard.writeText(md);
      copiedExchange.value = ex.id;
      clearTimeout(copiedExTimer);
      copiedExTimer = setTimeout(() => (copiedExchange.value = null), 1500);
      return true;
    } catch {
      showFlash(t("agentView.flash.copyFailed"), "error");
      return false;
    }
  }

  async function onShareExchange(ex: Exchange) {
    if (!canUse("sharing")) return unsupported();
    if (!current.value || !ex.user || sharingBusy.value) return;
    sharingBusy.value = true;
    try {
      shareLink.value = await api.createShare(current.value, ex.user.id);
      shareOpen.value = true;
    } catch (err) {
      showFlash(t("agentView.flash.shareFailed", { msg: (err as Error).message }), "error");
    } finally {
      sharingBusy.value = false;
    }
  }

  return {
    shareOpen, shareLink, copiedExchange, downloadCurrentMarkdown, copyExchange, onShareExchange,
  };
}

export type ShareApi = ReturnType<typeof useShare>;
