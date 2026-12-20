// Test support for the Web services settings page: a policy, what the server
// answers about it, the dependency proxy, and APIs that answer from memory.
import { vi } from "vitest";
import type {
  DependencyFill, DependencyRepository, DependencyReview, DependencyState, FillFile, FillPlan, FillSource, FillTarget, ImportResult, RepositoryCheck, RepositoryKind,
  RepositoryProblem, RepositorySettings, ReviewChoices, ReviewConflict,
} from "@/api/webDependencies";
import type { CapabilityView, NetworkService, NetworkStopped, SettingsPreview, SettingsRestart, WebServicePolicy, WebServicesSaved, WebServicesState } from "@/api/webServicesAdmin";

export const policy = (over: Partial<WebServicePolicy> = {}): WebServicePolicy => ({
  default_lease_seconds: 7200, max_per_session: 2, max_per_user: 4, max_total: 16, internal_port: 8080, cpus: 1, memory_mib: 512, ...over,
});

export const state = (over: Partial<WebServicesState> = {}): WebServicesState => ({
  settings: policy(),
  limits: { max_cpus: 2, max_memory_mib: 2048, max_pids_limit: 512, max_start_timeout_seconds: 300, max_services_per_user: 10, max_service_lease_seconds: 0, max_builds_per_user: 4, max_previews_per_user: 2 },
  build_limits: { cpus: 2, memory_mib: 2048, seconds: 600, disk_mib: 4096 },
  usage: { total: 3, users: {}, sessions: {} }, profiles: ["python-web"], restarting: [], ...over,
});

export const view = (over: Partial<CapabilityView> = {}): CapabilityView => ({
  profiles: [
    { profile: "python-web", version: "3.11", run: true, build: true, default_start: ["python3", "app.py"] },
    { profile: "java-web", version: "21", run: true, build: false, reason: "cannot build: build image pogo-web-build-java21 is not present on this Docker host", default_start: ["java", "-jar", "{{ARTIFACT}}"] },
  ],
  features: ["build", "artifact-launch"], negotiated: true, build_limits: { cpus: 2, memory_mib: 2048, seconds: 600, disk_mib: 4096 }, ...over,
});

/** What a runner and a gateway from before Web services come to. */
export const oldView = (): CapabilityView => ({
  profiles: [{ profile: "python-web", version: "", run: true, build: false }, { profile: "node-web", version: "", run: true, build: false }],
  features: [], negotiated: false,
  notes: ["the runner does not report capabilities; only its profile list is used", "the gateway does not report capabilities; Web services features stay off until it does"],
});

export const preview = (settings: WebServicePolicy, over: Partial<SettingsPreview> = {}): SettingsPreview => ({
  settings, limits: state().limits!, effects: { immediate: [], restart_required: [] }, restarts: [], over_limit: [], ...over,
});

export const restart = (name: string, over: Partial<SettingsPreview["restarts"][number]> = {}) => ({
  service_id: `ws_${name}`, name, owner: '"pogo"/"local"/"x"/"default"', session: "s1", state: "ready", changes: [{ field: "memory_mib", from: 512, to: 1024 }], ...over,
});

export function fakeApi(held: { state: WebServicesState; view?: CapabilityView } = { state: state() }) {
  const restarted: SettingsRestart[] = [];
  const api = {
    settings: vi.fn(async () => ({ state: { ...held.state, settings: { ...held.state.settings } } })),
    save: vi.fn(async (next: WebServicePolicy): Promise<WebServicesSaved> => {
      held.state = { ...held.state, settings: { ...next }, restarting: [...held.state.restarting, ...restarted] };
      return { settings: { ...next }, effects: { immediate: [], restart_required: [] }, restarted: [...restarted] };
    }),
    preview: vi.fn(async (next: WebServicePolicy, _signal?: AbortSignal) => preview(next)),
    capabilities: vi.fn(async () => held.view ?? view()),
  };
  return { api, held, restarted };
}

export const repository = (kind: RepositoryKind, over: Partial<DependencyRepository> = {}): DependencyRepository => ({
  kind, url: "", file_hosts: [], allow_private: false, account: { saved: false }, ...over,
});

export const foundOk = (over: Partial<RepositoryCheck> = {}): RepositoryCheck => ({ at: new Date().toISOString(), ok: true, code: "ok", message: "", milliseconds: 20, ...over });

/** Board 55's four: one with an account, one without, one that is empty, one that does not answer. */
export const dependencies = (over: Partial<DependencyState> = {}): DependencyState => ({
  repositories: [
    repository("maven", { url: "https://maven.aliyun.com/repository/public", account: { saved: true, type: "basic" }, updated_at: "2026-11-20T00:00:00Z" }),
    repository("go", { url: "https://goproxy.cn", updated_at: "2026-11-20T00:00:00Z" }),
    repository("pypi"),
    repository("npm", { url: "https://registry.npmmirror.com", updated_at: "2026-11-20T00:00:00Z" }),
  ],
  cache: {
    bytes: 3435973836, limit_bytes: 10737418240, entries: 4123,
    kinds: [{ kind: "maven", bytes: 2147483648, entries: 2100 }, { kind: "go", bytes: 1073741824, entries: 1200 }, { kind: "pypi", bytes: 0, entries: 0 }, { kind: "npm", bytes: 214748364, entries: 823 }],
  },
  ...over,
});

/** A file that an import has with other content than the one here. */
export const conflict = (key: string, over: Partial<ReviewConflict> = {}): ReviewConflict => ({
  key, kind: key.split("/")[0] as RepositoryKind,
  here: { sha256: "a".repeat(64), size: 2048, fetched: "2026-11-20T00:00:00Z" },
  import: { sha256: "b".repeat(64), size: 3072, fetched: "2026-11-25T00:00:00Z" },
  ...over,
});

/** An import into the base library that waits: two files are here with other content, one of them text. */
export const waitingReview = (over: Partial<DependencyReview> = {}): DependencyReview => ({
  id: "r1", created: "2026-11-27T01:00:00Z", expires: "2026-11-28T01:00:00Z", base: true, entries: 12, bytes: 4096, new: 8, same: 1, documents: 1, conflicts: 2,
  files: [conflict("maven/org/x/a/1.0/a-1.0.pom", { text: true, here: { sha256: "a".repeat(64), size: 2048, fetched: "2026-11-20T00:00:00Z", base: true } }), conflict("npm/file/b/b-1.0.0.tgz")],
  ...over,
});

/** What a proxy made of a local Maven repository and a folder of Python
 *  packages, which waits: one jar is here with other content. */
export const localReview = (over: Partial<DependencyReview> = {}): DependencyReview => ({
  id: "r9", created: "2026-11-27T01:00:00Z", expires: "2026-11-28T01:00:00Z", base: false, entries: 3416, bytes: 1288490188, new: 3410, same: 4, documents: 2, conflicts: 1, default: "keep",
  files: [conflict("maven/org/x/a/1.0/a-1.0.jar")],
  local: {
    forms: [
      { kind: "maven", form: "maven-repository", files: 3412, bytes: 1288490188, root: "home/me/.m2/repository" },
      { kind: "pypi", form: "python-packages", files: 2, bytes: 2048, root: "pkgs" },
    ],
    made: 2,
    skipped: [
      { why: "snapshot", count: 12, bytes: 1024 },
      { why: "records", count: 206, bytes: 4096, examples: ["home/me/.m2/repository/org/x/a/1.0/_remote.repositories"] },
      { why: "unknown", count: 3, bytes: 30, examples: ["README.md", "notes.txt", "pkgs/list.txt"] },
    ],
  },
  fits: { base: true, cache: true },
  ...over,
});

/** The proxy of today, with a base library. */
export const withBase = (over: Partial<DependencyState> = {}): DependencyState => {
  const now = dependencies();
  return dependencies({
    features: ["base-library", "import-review"],
    cache: { ...now.cache, base_bytes: 1073741824, base_entries: 1200, kinds: now.cache.kinds.map((row) => (row.kind === "go" ? { ...row, base_bytes: 1073741824, base_entries: 1200 } : { ...row, base_bytes: 0, base_entries: 0 })) },
    ...over,
  });
};

/** A proxy that also reads local repositories. */
export const withLocal = (over: Partial<DependencyState> = {}): DependencyState => withBase({ features: ["base-library", "import-review", "local-repositories"], ...over });

/** The proxy of today: every import waits to be looked at, and says where it fits. */
export const withSummary = (over: Partial<DependencyState> = {}): DependencyState => {
  const now = withBase();
  return withBase({ features: ["base-library", "import-review", "fill", "local-repositories", "versions", "import-summary"], cache: { ...now.cache, limit_entries: 20000 }, ...over });
};

/** Something a build did not get. */
export const missed = (kind: RepositoryKind, path: string, over: Partial<RepositoryProblem> = {}): RepositoryProblem => ({
  at: "2026-11-27T03:00:00Z", kind, path: `/${kind}/${path}`, client: "10.212.0.5", code: "not-configured", message: "x", status: 424, count: 1, ...over,
});

/** A fill, as the proxy says how far it is. */
export const fillOf = (over: Partial<DependencyFill> = {}): DependencyFill => ({
  id: "f1", state: "done", started: "2026-11-27T03:00:00Z", finished: "2026-11-27T03:01:00Z", target: { os: "linux", arch: "amd64" },
  found: 24, done: 24, fetched: 20, present: 3, failed: 1, bytes: 52428800, entries: 23,
  failures: [{ kind: "maven", path: "org.acme:z:${from.outside}", code: "unresolved", message: "no single version of it can be known here" }],
  ...over,
});

/** What the proxy would make of files, by their names. */
export function sourceOf(file: FillFile): FillSource {
  const name = file.name;
  if (name.endsWith(".tsv")) return { name, form: "missing", things: 5, skipped: [{ what: "left-pad", why: "no-version" }], skipped_count: 1 };
  if (name === "package-lock.json") return { name, form: "package-lock", kind: "npm", things: 4 };
  if (name === "pnpm-lock.yaml") {
    const skipped = [{ what: "git-dep@1.2.0", why: "not-registry" }, { what: "debug@4.3.4", why: "tarball-url" }, { what: "fsevents@2.3.3", why: "platform" }] as const;
    return { name, form: "pnpm-lock", kind: "npm", things: 28, skipped: [...skipped], skipped_count: 21 };
  }
  if (name === "pnpm8-lock.yaml") return { name, form: "pnpm-lock-6", kind: "npm", things: 30 };
  if (name === "go.sum") return { name, form: "go-sum", kind: "go", things: 3 };
  if (name.startsWith("requirements")) return { name, form: "requirements", kind: "pypi", things: 2, skipped: [{ what: "requests>=2", why: "no-version" }], skipped_count: 1 };
  if (name === "pom.xml") return { name, form: "pom", kind: "maven", things: 0, about: "org.acme:app:1" };
  return { name, form: "unknown", things: 0 };
}

/** The management of a dependency proxy, from memory. `answers` says what a test of a kind finds. */
export function fakeDependencies(held: {
  state: DependencyState; answers?: Partial<Record<RepositoryKind, RepositoryCheck>>; review?: DependencyReview; problems?: RepositoryProblem[]; fill?: DependencyFill;
} = { state: dependencies() }) {
  let saves = 0;
  const api = {
    state: vi.fn(async () => structuredClone(held.state)),
    save: vi.fn(async (kind: RepositoryKind, settings: RepositorySettings): Promise<DependencyRepository> => {
      const before = held.state.repositories.find((row) => row.kind === kind)!;
      const account = settings.account ? (settings.account.type === "none" ? { saved: false } : { saved: true, type: settings.account.type }) : before.account;
      const next = repository(kind, {
        url: settings.url, file_hosts: settings.file_hosts ?? [], allow_private: !!settings.allow_private, ...(settings.sumdb ? { sumdb: settings.sumdb } : {}),
        account: settings.url ? account : { saved: false }, updated_at: `2026-11-26T00:00:0${++saves}Z`,
      });
      held.state = { ...held.state, repositories: held.state.repositories.map((row) => (row.kind === kind ? next : row)) };
      return structuredClone(next);
    }),
    test: vi.fn(async (kind: RepositoryKind, _settings: RepositorySettings | null, _signal?: AbortSignal): Promise<RepositoryCheck> => held.answers?.[kind] ?? foundOk()),
    clean: vi.fn(async () => ({ entries: 12, bytes: 1048576 })),
    importArchive: vi.fn(async (_file: Blob, _options?: { signal?: AbortSignal; onProgress?: (part: number) => void; base?: boolean; conflicts?: string; summary?: boolean }): Promise<ImportResult> => ({ added: 3, present: 2, kept: 0, bytes: 4096 })),
    review: vi.fn(async (_signal?: AbortSignal): Promise<DependencyReview> => {
      if (!held.review) throw Object.assign(new Error("no such import waits to be reviewed"), { code: "NO_REVIEW", status: 404 });
      return structuredClone(held.review);
    }),
    reviewDiff: vi.fn(async (_id: string, key: string, _signal?: AbortSignal) => ({ key, diff: "  1 <project>\n- 2   <name>ours</name>\n+ 2   <name>theirs</name>\n", added: 1, removed: 1 })),
    commitReview: vi.fn(async (choices: ReviewChoices): Promise<ImportResult> => {
      const files = held.review?.files ?? [];
      const took = files.filter((file) => (choices.take ?? []).includes(file.key) || (choices.default === "take" && !(choices.keep ?? []).includes(file.key))).length;
      held.review = undefined;
      held.state = { ...held.state, review: undefined };
      return { added: 8, present: 1, kept: files.length - took, took, merged: 1, base: 12, bytes: 4096 };
    }),
    discardReview: vi.fn(async (_id: string) => {
      held.review = undefined;
      held.state = { ...held.state, review: undefined };
      return {};
    }),
    problems: vi.fn(async (_signal?: AbortSignal) => ({ problems: structuredClone(held.problems ?? []) })),
    planFill: vi.fn(async (files: FillFile[], _target: FillTarget, _signal?: AbortSignal): Promise<FillPlan> => {
      const sources = files.map(sourceOf);
      const kinds = [...new Set(sources.flatMap((source) => (source.kind ? [source.kind] : [])))];
      return { sources, things: kinds.map((kind) => ({ kind, count: sources.filter((source) => source.kind === kind).reduce((sum, source) => sum + source.things, 0) })) };
    }),
    startFill: vi.fn(async (files: FillFile[], target: FillTarget): Promise<DependencyFill> => {
      held.fill = fillOf({ state: "running", target, found: 9, done: 0, fetched: 0, present: 0, failed: 0, bytes: 0, entries: 0, failures: [], finished: undefined, sources: files.map(sourceOf) });
      return structuredClone(held.fill);
    }),
    fill: vi.fn(async (_signal?: AbortSignal): Promise<DependencyFill> => {
      if (!held.fill) throw Object.assign(new Error("there has been no fill since the proxy started"), { code: "NO_FILL", status: 404 });
      return structuredClone(held.fill);
    }),
    stopFill: vi.fn(async (): Promise<DependencyFill> => {
      held.fill = { ...held.fill!, state: "stopped", finished: "2026-11-27T03:02:00Z" };
      return structuredClone(held.fill);
    }),
  };
  return { api, held };
}

export const networkService = (name: string, over: Partial<NetworkService> = {}): NetworkService => ({
  service_id: `ws_${name}`, name, owner: '"pogo"/"local"/"x"/"default"', state: "ready", ...over,
});

export function fakeNetwork(held: { services: NetworkService[]; outcome?: NetworkStopped } = { services: [] }) {
  const api = {
    network: vi.fn(async () => ({ services: [...held.services] })),
    stopNetwork: vi.fn(async (): Promise<NetworkStopped> => {
      const outcome = held.outcome ?? { stopped: held.services.length, failed: [] };
      held.services = held.services.filter((row) => outcome.failed.some((left) => left.service_id === row.service_id));
      return outcome;
    }),
  };
  return { api, held };
}
