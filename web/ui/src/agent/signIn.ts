// Why a sign-in was refused, as the one line under the field (ui-details 43).
//
// A refusal names the likely cause and the next step. The raw failure — an
// HTTP status, a fetch error — is never the sentence; it is at most the detail
// in brackets of the one case nothing better is known about.

export type SignInMode = "token" | "password";

/** A message key of the signIn namespace, and what it interpolates. */
export interface SignInProblem {
  key: string;
  params?: Record<string, string>;
}

/** The line for a key or a password the server would not take. */
export function signInProblem(error: unknown, mode: SignInMode): SignInProblem {
  const status = (error as { status?: unknown } | null | undefined)?.status;
  if (status === 401) return { key: mode === "token" ? "signIn.keyWrong" : "signIn.passwordWrong" };
  // The server stops counting guesses for a quarter of an hour.
  if (status === 429) return { key: "signIn.locked" };
  // fetch rejects with a TypeError when no answer came back at all.
  if (typeof status !== "number" && error instanceof TypeError) return { key: "signIn.offline" };
  if (typeof status === "number") return { key: "signIn.failed", params: { reason: `HTTP ${status}` } };
  const detail = error instanceof Error ? error.message.trim() : "";
  return detail ? { key: "signIn.failed", params: { reason: detail } } : { key: "signIn.offline" };
}

/**
 * The line for a key the page arrived with and the server refused before
 * anything was typed: the one in the link, or the one this tab had kept.
 */
export function refusedKeyProblem(fromLink: boolean): SignInProblem {
  return { key: fromLink ? "signIn.linkKeyExpired" : "signIn.storedKeyExpired" };
}

/** What a key is checked as: what was typed, without the spaces a copy brings along. */
export function cleanKey(typed: string): string {
  return typed.trim();
}

/**
 * Whether the server's answer to "who am I" (GET /api/auth/status, which
 * anyone may ask) says this page is signed in: an account by name, or the
 * holder of the operator's key. A page that is not asks for nothing else —
 * the rest would only be refused, and a visitor's console stays clean.
 */
export function signedIn(status: { user?: string | null; admin?: boolean | null }): boolean {
  return !!status.user || status.admin === true;
}
