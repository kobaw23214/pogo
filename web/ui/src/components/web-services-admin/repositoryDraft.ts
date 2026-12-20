// What the settings page edits of a repository that dependencies come from: a
// draft beside the saved settings, what of it is different, what cannot be
// saved, and what is sent. Plain functions; useDependencies.ts holds the state.
import type { DependencyRepository, RepositoryKind, RepositorySettings } from "@/api/webDependencies";

export const REPOSITORY_KINDS: readonly RepositoryKind[] = ["maven", "go", "pypi", "npm"];

/** The names of the four; they are the same in every language but for the second. */
export const REPOSITORY_NAMES: Record<RepositoryKind, string> = { maven: "Maven", go: "Go", pypi: "PyPI", npm: "npm" };

/** An address of each kind, as an example of what one looks like. */
export const REPOSITORY_EXAMPLES: Record<RepositoryKind, string> = {
  maven: "https://maven.aliyun.com/repository/public",
  go: "https://goproxy.cn",
  pypi: "https://mirrors.aliyun.com/pypi/simple",
  npm: "https://registry.npmmirror.com",
};
export const SUMDB_EXAMPLE = "https://sum.golang.org";

export type AccountType = "none" | "basic" | "bearer";

/** An account as it is typed. It only goes in: nothing of a saved one comes back. */
export interface AccountDraft {
  type: AccountType;
  username: string;
  secret: string;
}

export interface RepositoryDraft {
  url: string;
  fileHosts: string[];
  allowPrivate: boolean;
  sumdb: string;
  /** Null: whatever is saved stays. */
  account: AccountDraft | null;
}

export type RepositoryField = "url" | "account" | "file_hosts" | "allow_private" | "sumdb";

/** What the form calls a field, as a key of webServiceSettings.repos.form. */
export const FIELD_NAMES: Record<RepositoryField, string> = { url: "url", account: "account", file_hosts: "hosts", allow_private: "private", sumdb: "sumdb" };

export function draftOf(saved: DependencyRepository): RepositoryDraft {
  return { url: saved.url, fileHosts: [...(saved.file_hosts ?? [])], allowPrivate: saved.allow_private, sumdb: saved.sumdb ?? "", account: null };
}

function parse(text: string): URL | null {
  try {
    return new URL(text.trim());
  } catch {
    return null;
  }
}

/** An address the way the proxy keeps it: no slash at its end, the host in lower case. */
function normal(text: string): string {
  const url = parse(text);
  return url ? `${url.protocol}//${url.host}${url.pathname.replace(/\/+$/, "")}${url.search}${url.hash}` : text.trim();
}

/** The scheme, host and port, all that an account is ever sent to. */
export function originOf(text: string): string {
  return parse(text)?.origin ?? "";
}

/** How an address is shown in a row: https goes without saying. */
export function shownAddress(text: string): string {
  return text.trim().replace(/^https:\/\//i, "").replace(/\/+$/, "");
}

/** The address that the draft has; without one nothing else of it counts. */
export const addressOf = (draft: RepositoryDraft) => draft.url.trim();

const sameHosts = (a: readonly string[], b: readonly string[]) => a.length === b.length && a.every((host) => b.includes(host));

export function changedFields(saved: DependencyRepository, draft: RepositoryDraft): RepositoryField[] {
  if (!addressOf(draft)) return saved.url ? ["url"] : [];
  const fields: RepositoryField[] = [];
  if (normal(saved.url) !== normal(draft.url)) fields.push("url");
  if (draft.account && (draft.account.type !== "none" || saved.account.saved)) fields.push("account");
  if (!sameHosts(saved.file_hosts ?? [], draft.fileHosts)) fields.push("file_hosts");
  if (saved.allow_private !== draft.allowPrivate) fields.push("allow_private");
  if (saved.kind === "go" && normal(saved.sumdb ?? "") !== normal(draft.sumdb)) fields.push("sumdb");
  return fields;
}

/** The draft's own changes on top of settings that were saved in the meantime. */
export function rebase(draft: RepositoryDraft, before: DependencyRepository, after: DependencyRepository): RepositoryDraft {
  const next = draftOf(after);
  for (const field of changedFields(before, draft)) {
    if (field === "url") next.url = draft.url;
    else if (field === "account") next.account = draft.account;
    else if (field === "file_hosts") next.fileHosts = [...draft.fileHosts];
    else if (field === "allow_private") next.allowPrivate = draft.allowPrivate;
    else next.sumdb = draft.sumdb;
  }
  return next;
}

/** A saved account was entered for another address: it is entered again, or removed. */
export function accountIsElsewhere(saved: DependencyRepository, draft: RepositoryDraft): boolean {
  return saved.account.saved && !draft.account && !!addressOf(draft) && originOf(saved.url) !== originOf(draft.url);
}

/** Why something cannot be saved, as a key of webServiceSettings.repos.problem. */
export type RepositoryProblemKey =
  | "unreadable" | "scheme" | "http" | "account" | "query"
  | "accountElsewhere" | "username" | "usernameColon" | "password" | "key" | "keySpaces"
  | "refused";

/** The proxy checks the same and more; what it alone knows comes back as a refusal. */
function addressProblem(text: string, allowPrivate: boolean): RepositoryProblemKey | "" {
  const trimmed = text.trim();
  const scheme = /^([a-z][a-z0-9+.-]*):\/\//i.exec(trimmed)?.[1]?.toLowerCase();
  if (scheme !== "https" && scheme !== "http") return "scheme";
  const url = parse(trimmed);
  if (!url || trimmed.length > 1024 || /\s/.test(trimmed)) return "unreadable";
  if (/^[^/]*\/\/[^/?#]*@/.test(trimmed)) return "account";
  if (/[?#]/.test(trimmed)) return "query";
  if (scheme === "http" && !allowPrivate) return "http";
  return "";
}

/** What stands in the way of saving the draft, by field. */
export function problemsOf(saved: DependencyRepository, draft: RepositoryDraft): Partial<Record<RepositoryField, RepositoryProblemKey>> {
  if (!addressOf(draft)) return {};
  const found: Partial<Record<RepositoryField, RepositoryProblemKey>> = {};
  const url = addressProblem(draft.url, draft.allowPrivate);
  if (url) found.url = url;
  if (saved.kind === "go" && draft.sumdb.trim()) {
    const sumdb = addressProblem(draft.sumdb, draft.allowPrivate);
    if (sumdb) found.sumdb = sumdb;
  }
  const account = draft.account;
  if (accountIsElsewhere(saved, draft)) found.account = "accountElsewhere";
  else if (account?.type === "basic") {
    if (!account.username) found.account = "username";
    else if (account.username.includes(":")) found.account = "usernameColon";
    else if (!account.secret) found.account = "password";
  } else if (account?.type === "bearer") {
    if (!account.secret) found.account = "key";
    else if (!/^[\x21-\x7e]+$/.test(account.secret)) found.account = "keySpaces";
  }
  return found;
}

/** What a save or a test of the draft sends. */
export function settingsOf(saved: DependencyRepository, draft: RepositoryDraft): RepositorySettings {
  const url = addressOf(draft);
  if (!url) return { url: "" };
  const account = draft.account;
  return {
    url,
    file_hosts: [...draft.fileHosts],
    allow_private: draft.allowPrivate,
    ...(saved.kind === "go" && draft.sumdb.trim() ? { sumdb: draft.sumdb.trim() } : {}),
    ...(account ? { account: account.type === "basic" ? { type: account.type, username: account.username, secret: account.secret } : account.type === "bearer" ? { type: account.type, secret: account.secret } : { type: account.type } } : {}),
  };
}

/** Tells one draft from another: a test answers for one of them. */
export function draftKey(saved: DependencyRepository, draft: RepositoryDraft): string {
  return JSON.stringify([saved.updated_at ?? "", settingsOf(saved, draft)]);
}
