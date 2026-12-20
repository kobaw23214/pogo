// The dependency proxy of Web services as an administrator manages it
// (web/web_deps.go; the shapes are pogo/webdeps/types.go): where the
// dependencies of builds come from, and the cache of what was fetched.
import { getLocale } from "@/i18n";
import { authHeaders, reportRefusal } from "./client";
import { hostAPIError } from "./hostErrorCopy";
import { studioRequest } from "./platform";

export type RepositoryKind = "maven" | "go" | "pypi" | "npm";

/** A connection test. One that failed is an answer, not an error. */
export interface RepositoryCheck {
  at: string;
  /** It is a repository of its kind, and its files can be got. */
  ok: boolean;
  code: string;
  message: string;
  milliseconds: number;
  /** The host that code is about, and what it answered with. */
  host?: string;
  status?: number;
  /** Hosts that files are on and that are not allowed yet. */
  missing_hosts?: string[];
}

/** Something a build did not get. */
export interface RepositoryProblem {
  at: string;
  kind?: RepositoryKind;
  path: string;
  client: string;
  code: string;
  message: string;
  host?: string;
  status: number;
  count: number;
  /** It is there by now: an import or a fill brought it. */
  present?: boolean;
}

export interface DependencyRepository {
  kind: RepositoryKind;
  /** Empty: none, builds get what is in the cache. */
  url: string;
  file_hosts: string[];
  allow_private: boolean;
  /** Go's checksum database. */
  sumdb?: string;
  /** All that is ever said about a saved account. */
  account: { saved: boolean; type?: "basic" | "bearer" };
  updated_at?: string;
  /** The last test since the settings were saved; in the proxy's memory only. */
  check?: RepositoryCheck;
  last_problem?: RepositoryProblem;
}

export interface CacheUsage {
  /** Of all of it, the base library too. */
  bytes: number;
  /** Of what is not in the base library. */
  limit_bytes: number;
  entries: number;
  /** The same content under two names counts once in bytes and twice here. */
  kinds: { kind: RepositoryKind; bytes: number; entries: number; base_bytes?: number; base_entries?: number }[];
  /** The proxy has just started and has not counted all of it yet. */
  counting?: boolean;
  /** The base library: what nothing removes to make room. An older proxy has none. */
  base_bytes?: number;
  base_entries?: number;
  /** How many entries the cache and the base library have together at most; a
   *  proxy without "import-summary" leaves it out. */
  limit_entries?: number;
}

/** What a proxy does beyond what every version does. */
export type DependencyFeature = "base-library" | "import-review" | "fill" | "local-repositories" | "versions" | "import-summary";

export interface DependencyState {
  /** One of each kind, in the order maven, go, pypi, npm. */
  repositories: DependencyRepository[];
  cache: CacheUsage;
  features?: DependencyFeature[];
  /** An import that waits for an administrator's choices, without its files. */
  review?: DependencyReview;
  /** Exports that the installation came with, imported into the base library when the proxy starts. */
  seeds?: DependencySeed[];
}

/** An export that the installation came with (an offline bundle's managed-web/deps-seed/). */
export interface DependencySeed {
  name: string;
  bytes: number;
  sha256?: string;
  /** "new": it came after the proxy started, and is imported when it starts again. */
  state: "pending" | "importing" | "done" | "failed" | "new";
  at?: string;
  result?: ImportResult;
  error?: string;
  code?: string;
  /** It was imported, and the file is not there any more; what it brought stays. */
  gone?: boolean;
}

/** Of the cache: what is not in the base library (the default), the base library, or both. */
export type CacheScope = "cache" | "base" | "all";

/** What is taken of a file that is here with other content. */
export type ConflictChoice = "keep" | "take";

export interface ImportOptions {
  /** Into the base library. */
  base?: boolean;
  /** "review": nothing is taken until an administrator has chosen. */
  conflicts?: ConflictChoice | "review";
  /** The import waits until an administrator has seen what it has and where it
   *  fits (DependencyReview.local and .fits): an export too with a proxy that has
   *  "import-summary", only a local repository with an older one. */
  summary?: boolean;
}

/** What a local repository was found to be: ~/.m2/repository, Go's
 *  $GOMODCACHE/cache/download, wheels and source archives in a folder. */
export type LocalForm = "maven-repository" | "go-download-cache" | "python-packages";

/** Why files of a local repository are left out (pogo/webdeps/types.go). */
export type LocalSkipWhy = "snapshot" | "records" | "partial" | "sumdb" | "npm-cache" | "outside" | "duplicate" | "system" | "unknown";

/** What an import made of a local repository: an archive that is not an export. */
export interface LocalSummary {
  forms: { kind: RepositoryKind; form: LocalForm; files: number; bytes: number; root?: string }[];
  /** Lists of versions made of what it has, which builds find versions by. */
  made?: number;
  skipped?: { why: LocalSkipWhy; count: number; bytes: number; examples?: string[] }[];
}

export interface FileVersion {
  sha256: string;
  size: number;
  fetched: string;
  base?: boolean;
}

/** A file that an import has with other content than the one here. */
export interface ReviewConflict {
  key: string;
  kind: RepositoryKind;
  here: FileVersion;
  import: FileVersion;
  /** Both are small files of text, which can be compared line by line. */
  text?: boolean;
}

export interface DependencyReview {
  id: string;
  created: string;
  expires: string;
  base: boolean;
  entries: number;
  bytes: number;
  new: number;
  same: number;
  /** Lists of versions and the like that are here with other content: taken as without a review. */
  documents: number;
  conflicts: number;
  /** The first of the conflicts, by key; not in the state. */
  files?: ReviewConflict[];
  /** What the import asked for of the files with other content, which choosing begins with. */
  default?: ConflictChoice;
  /** What was made of a local repository; absent for an export. */
  local?: LocalSummary;
  /** Of an import that asked for a summary: whether all of it fits into the base
   *  library, and into the cache. */
  fits?: { base: boolean; cache: boolean };
}

export interface ReviewChoices {
  id: string;
  /** Of the files that are not named. */
  default: ConflictChoice;
  take?: string[];
  keep?: string[];
  /** Into the base library or not, where that is other than the import asked for. */
  base?: boolean;
}

/** The machine that a fill gets things for: which of npm's packages for one
 *  platform, and which of PyPI's wheels, are taken. */
export interface FillTarget {
  os: "linux";
  arch: "amd64" | "arm64";
  /** "3.11" takes the wheels it can use; absent, those of every version. */
  python?: string;
}

export interface FillFile {
  name: string;
  content: string;
}

export type FillForm = "missing" | "package-lock" | "pnpm-lock" | "pnpm-lock-6" | "go-sum" | "requirements" | "pom" | "unknown";

export type FillSkipWhy = "no-version" | "not-registry" | "platform" | "tarball-url" | "unreadable" | "snapshot" | "modules";

/** One file of a fill, as it was understood. */
export interface FillSource {
  name: string;
  form: FillForm;
  kind?: RepositoryKind;
  /** Of it, what is to be got to begin with. */
  things: number;
  /** A Maven project's groupId:artifactId:version. */
  about?: string;
  skipped?: { what: string; why: FillSkipWhy }[];
  skipped_count?: number;
  /** Of each reason, how many were skipped; those for another platform last. */
  skipped_by?: { why: FillSkipWhy; count: number }[];
  /** Of a list of misses: the machine that it was made on, as far as it says. */
  target?: FillTarget;
}

export interface FillPlan {
  sources: FillSource[];
  things: { kind: RepositoryKind; count: number }[];
  /** Kinds that it has and that this proxy has no repository for. */
  unreachable?: RepositoryKind[];
}

export interface FillFailure {
  kind: RepositoryKind;
  path: string;
  code: string;
  message: string;
}

/** A fill that goes on, or the last one; in the proxy's memory only. */
export interface DependencyFill {
  id: string;
  state: "running" | "done" | "stopped";
  started: string;
  finished?: string;
  target: FillTarget;
  /** Following Maven's projects and PyPI's pages finds more while it goes on. */
  found: number;
  done: number;
  fetched: number;
  present: number;
  failed: number;
  bytes: number;
  /** What broke off, was not answered in time or could not be connected to,
   *  and was asked for once more before the fill ended (checksums not
   *  counted); what still did not come is among `failed`. Absent when none. */
  retried?: number;
  /** What an export of it has. */
  entries: number;
  failures?: FillFailure[];
  /** Of each kind, how many entries an export of it has. */
  kinds?: { kind: RepositoryKind; count: number }[];
  current?: string[];
  sources?: FillSource[];
  /** The name of the file that its export downloads as (the app's). */
  export_name?: string;
}

/** The two files of a conflict, compared as the rest of the Web UI compares files. */
export interface ReviewDiff {
  key: string;
  diff: string;
  added: number;
  removed: number;
}

export interface RepositoryAccount {
  type: "none" | "basic" | "bearer";
  username?: string;
  secret?: string;
}

/** What a PUT replaces a repository's settings with. Without account the saved
 *  one stays, as long as the address has the same scheme, host and port. */
export interface RepositorySettings {
  url: string;
  file_hosts?: string[];
  allow_private?: boolean;
  sumdb?: string;
  account?: RepositoryAccount;
}

/** Without any field everything; otherwise what all of them apply to. */
export interface CleanRequest {
  kinds?: RepositoryKind[];
  unused_seconds?: number;
  /** The cache when absent: the base library is cleaned only when it is asked for. */
  scope?: CacheScope;
}

export interface CleanResult {
  entries: number;
  bytes: number;
}

export interface ImportResult {
  added: number;
  present: number;
  /** Different here, and left as they are here. */
  kept: number;
  bytes: number;
  /** Different here, and the import's taken in their place. */
  took?: number;
  /** Lists of versions of the base library that have those of both now. */
  merged?: number;
  /** Of the import's entries, how many are in the base library now. */
  base?: number;
  /** Nothing has been taken yet: the import waits for an administrator's choices. */
  review?: DependencyReview;
  /** What was made of a local repository. */
  local?: LocalSummary;
}

const ROOT = "/api/web-services/dependencies";
const repository = (kind: RepositoryKind) => `${ROOT}/repositories/${kind}`;

export const webDependenciesApi = {
  state: (signal?: AbortSignal) => studioRequest<DependencyState>("GET", ROOT, undefined, signal),
  save: (kind: RepositoryKind, settings: RepositorySettings) => studioRequest<DependencyRepository>("PUT", repository(kind), settings),
  /** Tests settings that are not saved, or with null the saved ones. Takes up to half a minute. */
  test: (kind: RepositoryKind, settings: RepositorySettings | null, signal?: AbortSignal) =>
    studioRequest<RepositoryCheck>("POST", `${repository(kind)}/test`, settings ? { settings } : {}, signal),
  clean: (request: CleanRequest) => studioRequest<CleanResult>("POST", `${ROOT}/cache/clean`, request),
  importArchive,
  /** The import that waits, with its files. 404 NO_REVIEW when there is none. */
  review: (signal?: AbortSignal) => studioRequest<DependencyReview>("GET", `${ROOT}/cache/review`, undefined, signal),
  reviewDiff: (id: string, key: string, signal?: AbortSignal) =>
    studioRequest<ReviewDiff>("GET", `${ROOT}/cache/review/diff?${new URLSearchParams({ id, key })}`, undefined, signal),
  commitReview: (choices: ReviewChoices) => studioRequest<ImportResult>("POST", `${ROOT}/cache/review/commit`, choices),
  discardReview: (id: string) => studioRequest<Record<string, never>>("DELETE", `${ROOT}/cache/review?${new URLSearchParams({ id })}`),
  /** What builds did not get lately, the latest first. */
  problems: (signal?: AbortSignal) => studioRequest<{ problems: RepositoryProblem[] }>("GET", `${ROOT}/problems`, undefined, signal),
  planFill: (files: FillFile[], target: FillTarget, signal?: AbortSignal) => studioRequest<FillPlan>("POST", `${ROOT}/fill/plan`, { files, target }, signal),
  startFill: (files: FillFile[], target: FillTarget) => studioRequest<DependencyFill>("POST", `${ROOT}/fill`, { files, target }),
  /** 404 NO_FILL when there was none since the proxy started. */
  fill: (signal?: AbortSignal) => studioRequest<DependencyFill>("GET", `${ROOT}/fill`, undefined, signal),
  stopFill: () => studioRequest<DependencyFill>("POST", `${ROOT}/fill/stop`, {}),
};

export type WebDependenciesApi = typeof webDependenciesApi;

/** Where the cache is downloaded from. It may be gigabytes, which the browser
 *  writes to disk itself; a link cannot carry a header, so the key goes along. */
export function cacheExportURL(kinds: readonly RepositoryKind[], scope?: CacheScope): string {
  const query = new URLSearchParams(kinds.map((kind) => ["kind", kind]));
  if (scope && scope !== "all") query.set("scope", scope);
  return withKey(`${ROOT}/cache/export`, query);
}

/** What builds did not get lately, as a file to take to where the repositories can be reached. */
export function missingListURL(): string {
  return withKey(`${ROOT}/problems/missing`, new URLSearchParams());
}

/** What the last fill got, as a file that an import takes. */
export function fillExportURL(): string {
  return withKey(`${ROOT}/fill/export`, new URLSearchParams());
}

function withKey(path: string, query: URLSearchParams): string {
  const bearer = new Headers(authHeaders()).get("Authorization")?.replace(/^Bearer /, "");
  if (bearer) query.set("token", bearer);
  return `${path}${query.size ? `?${query}` : ""}`;
}

/** Sends an exported cache, or a local repository (tar, or tar.gz), saying how
 *  much of it has gone: fetch cannot. The proxy takes all of it or nothing. */
function importArchive(file: Blob, options: { signal?: AbortSignal; onProgress?: (part: number) => void } & ImportOptions = {}): Promise<ImportResult> {
  const { signal, onProgress } = options;
  const query = new URLSearchParams();
  if (options.base) query.set("base", "1");
  if (options.conflicts) query.set("conflicts", options.conflicts);
  if (options.summary) query.set("summary", "1");
  if (signal?.aborted) return Promise.reject(new DOMException("aborted", "AbortError"));
  return new Promise<ImportResult>((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    const abort = () => xhr.abort();
    const settle = (done: () => void) => {
      signal?.removeEventListener("abort", abort);
      done();
    };
    xhr.open("POST", `${ROOT}/cache/import${query.size ? `?${query}` : ""}`);
    const headers = new Headers(authHeaders());
    headers.set("Accept-Language", getLocale());
    headers.set("Content-Type", "application/x-tar");
    headers.forEach((value, key) => xhr.setRequestHeader(key, value));
    xhr.upload.onprogress = (event) => {
      if (event.lengthComputable) onProgress?.(event.loaded / event.total);
    };
    xhr.onload = () => settle(() => {
      if (xhr.status === 401) reportRefusal();
      let data: unknown;
      try { data = JSON.parse(xhr.responseText); } catch { data = undefined; }
      if (xhr.status >= 200 && xhr.status < 300 && data) {
        resolve(data as ImportResult);
        return;
      }
      const refusal = data as { error?: unknown; code?: unknown } | undefined;
      const message = typeof refusal?.error === "string" ? refusal.error : xhr.responseText.trim() || `HTTP ${xhr.status}`;
      // As studioRequest has it: the answer is details, and the proxy's own details are in that.
      reject(Object.assign(hostAPIError(message), { status: xhr.status, details: data, ...(typeof refusal?.code === "string" ? { code: refusal.code } : {}) }));
    });
    xhr.onerror = () => settle(() => reject(Object.assign(new Error("network"), { code: "NETWORK" })));
    xhr.onabort = () => settle(() => reject(new DOMException("aborted", "AbortError")));
    signal?.addEventListener("abort", abort, { once: true });
    xhr.send(file);
  });
}
