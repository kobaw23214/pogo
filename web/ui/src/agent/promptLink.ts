// A link that opens an Agent with words already in its box
// (docs/prompt-links.md): /a/<agent>?prompt=<text>, with c=<conversation> to
// put them in one conversation. The words are only put in the box: the
// person reads them and presses Enter, or not. A link is not the person, so
// what it carries is never sent on its own, and what the box refuses as a
// prompt (composerIntent.ts) it refuses here too.

/** The query parameter that carries the words. */
export const PROMPT_LINK_PARAM = "prompt";

/** The most characters a link puts in the box; the rest is dropped. */
export const MAX_PROMPT_LINK = 8000;

/**
 * The words a link asks to put in the box, or null when it asks for none.
 * Line ends are made "\n". Control characters other than tab and line end
 * are dropped, and so are the marks that change which way text runs and the
 * zero-width space: invisible in the box, they could make the words read as
 * something they are not. The joiner emoji are made with stays.
 */
export function requestedPrompt(search: string): string | null {
  const raw = new URLSearchParams(search).get(PROMPT_LINK_PARAM);
  if (raw === null) return null;
  const text = raw.replace(/\r\n?/g, "\n")
    // eslint-disable-next-line no-control-regex
    .replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f\u200b\u200e\u200f\u202a-\u202e\u2060\u2066-\u2069\ufeff]/g, "").trim();
  if (!text) return null;
  return [...text].slice(0, MAX_PROMPT_LINK).join("");
}

/** The address without one of its parameters: a link's request, once done, leaves it. */
export function withoutParam(href: string, name: string): string {
  const url = new URL(href, "http://pogo.invalid");
  url.searchParams.delete(name);
  return `${url.pathname}${url.search}${url.hash}`;
}

/** The address without its words, so a reload or the back button does not put them in again. */
export function withoutPrompt(href: string): string {
  return withoutParam(href, PROMPT_LINK_PARAM);
}

/** A link to the Agent's page with the words in its box, in a conversation when one is named. */
export function promptLink(agentId: string, text: string, conversation = ""): string {
  const params = new URLSearchParams();
  if (conversation) params.set("c", conversation);
  params.set(PROMPT_LINK_PARAM, text);
  return `/a/${encodeURIComponent(agentId)}?${params.toString()}`;
}

/** What the box holds once the link's words are in: after the person's own draft, never in its place. */
export function withPrompt(draft: string, text: string): { text: string; appended: boolean } {
  if (!draft.trim()) return { text, appended: false };
  return { text: `${draft.replace(/\s+$/, "")}\n\n${text}`, appended: true };
}
