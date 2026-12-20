// Web services for a trial instance, which has no runner to run any: the page's
// requests to /api/web-units and to a conversation's /web-services are answered
// here, inside the browser (page.route), from a small model that changes as the
// page asks it to. The answers have the shapes of pogo/web/web_units.go and
// web_services.go. What is pushed over a conversation's stream is not faked: the
// panel's own polling brings what changed, and the pushes have unit tests.
//
//   const fake = await install(page, { units: boardUnits(), sites: [boardSite()] });
//   fake.calls                          every request, as { method, path, body }
//   fake.unit(id), fake.site(id)        the model, to change behind the page's back
//   fake.fail(/pattern/, 409, {...})    the next matching request is refused
const now = () => Date.now();
const iso = (ago = 0) => new Date(now() - ago).toISOString();
const MIN = 60000, HOUR = 60 * MIN, DAY = 24 * HOUR, MIB = 2 ** 20;
const ADDRESS = (n) => `/_pogo/web/${n.toString(16).padStart(48, "3f9a2c7d")}/`;

const MANIFEST_JAVA = {
  schema: 1, name: "扩线原料", profile: "java-web", version: "17",
  build: [{ toolchain: "java-17", workdir: "web", argv: ["mvn", "-B", "-DskipTests", "package"] }],
  test: [{ toolchain: "java-17", workdir: "web", argv: ["mvn", "-B", "test"], report: "target/surefire-reports" }],
  artifact: { include: ["web/target/expand-mcp.jar"], entry: "web/target/expand-mcp.jar" },
  start: ["java", "-jar", "expand-mcp.jar"], health: "/health", start_timeout_seconds: 120,
  resources: { cpus: 1, memory_mib: 768 },
  env: [{ name: "EXPAND_DATA_DIR", value: "/data" }, { name: "EXPAND_MCP_TOKEN", secret: true }, { name: "GEO_API_KEY", secret: true }],
};
const MANIFEST_PLAIN = { schema: 1, profile: "python-web", version: "3.11", start: ["python3", "app.py"], health: "/" };

const step = (kind, state, extra = {}) => ({ kind, name: kind, state, ...extra });
/** A build under way, as far as `at`: 0 source, 1 build, 2 test, 3 start. */
function run(id, at, since, extra = {}) {
  const started = (n) => iso(since - n * 3000);
  const steps = [step("source", "pending"), step("build", "pending", { toolchain: "java-17", argv: ["mvn", "-B", "-DskipTests", "package"] }), step("test", "pending", { toolchain: "java-17", argv: ["mvn", "-B", "test"] }), step("start", "pending")];
  steps.forEach((s, i) => {
    if (i < at) Object.assign(s, { state: "succeeded", started_at: started(i), finished_at: started(i + 1), log_bytes: 2048 });
    else if (i === at) Object.assign(s, { state: "running", started_at: started(i), log_bytes: 1024 });
  });
  return { build_id: id, purpose: "deploy", activate: true, state: at === 3 ? "activating" : at === 2 ? "testing" : at === 0 ? "preparing" : "building", steps, created_at: iso(since), updated_at: iso(0), ...extra };
}

function version(number, extra = {}) {
  return {
    number, base: number - 1, source: "edit", note: "", digest: `sha256:9f2c${String(number).padStart(56, "0")}a81d`, files: 62, bytes: 1887437, added: 0, modified: 1, deleted: 0,
    created_at: iso((9 - number) * DAY), created_by: "", current: false, profile: "java-web", profile_version: "17", builds: true, ready_at: iso((9 - number) * DAY), outcome: { state: "ready", at: iso((9 - number) * DAY) },
    build_id: `b${number}`, result: { digest: `sha256:9f2c${String(number).padStart(56, "0")}a81d`, entry: "expand-mcp.jar" }, ...extra,
  };
}
/** The build a version came from: it passed, or it did not where the version says so. */
function madeBy(v, age) {
  const failed = !!v.outcome && v.outcome.state === "failed", made = run(v.build_id, failed ? 1 : 4, age, { state: failed ? "failed" : "succeeded", service_version: v.number, finished_at: iso(age - 22000), updated_at: iso(age - 22000) });
  const at = (seconds) => iso(age - seconds * 1000);
  Object.assign(made.steps[0], { started_at: at(0), finished_at: at(1) });
  Object.assign(made.steps[1], { started_at: at(1), finished_at: at(15), ...(failed ? { state: "failed", exit_code: 1 } : {}) });
  if (failed) return { ...made, error: v.outcome.error, excerpt: v.outcome.excerpt };
  Object.assign(made.steps[2], { started_at: at(15), finished_at: at(19) }); Object.assign(made.steps[3], { started_at: at(19), finished_at: at(22) });
  return { ...made, tests: { passed: 14, failed: 0, skipped: 0 } };
}

const unit = (id, name, profile, profile_version, extra = {}) => ({
  id, name, agent: "", detached: false, slot_name: id, origin: "new", profile, profile_version, builds: profile === "java-web" || profile === "go-web", service_id: `ws-${id}`, state: "ready", running: true, busy: false,
  generation: 3, current_version: 1, latest_version: 1, created_at: iso(30 * DAY), created_by: "", updated_at: iso(HOUR), started_at: iso(3 * DAY), last_health_check: { checked_at: iso(4000), relative_path: "/health", upstream_status: 200, result: "ok" }, ...extra,
});

/** The services of board 50. */
function boardUnits() {
  return [
    unit("unit-expand", "扩线原料", "java-web", "17", {
      current_version: 7, latest_version: 7, generation: 9,
      versions: [
        version(7, { note: "给富化接口加上超时", modified: 2, created_at: iso(17 * HOUR) }),
        version(6, { note: "导入 expand-mcp-v5.zip", source: "import", modified: 5, created_at: iso(3 * DAY) }),
        version(5, { note: "把数据目录改成读环境变量", created_at: iso(4 * DAY) }),
        version(4, { note: "加上文件上传", added: 2, modified: 4, created_at: iso(5 * DAY), ready_at: undefined, result: undefined, outcome: { state: "failed", at: iso(5 * DAY), error: { code: "BUILD_FAILED", message: "the build failed" }, build_id: "b4", excerpt: "UploadController.java:42: 错误: 找不到符号" } }),
        version(3, { note: "富化结果按来源分组", modified: 3, created_at: iso(8 * DAY) }),
        version(2, { note: "健康检查换成 /health", created_at: iso(9 * DAY) }),
        version(1, { base: 0, source: "new", modified: 0, files: 58, created_at: iso(12 * DAY) }),
      ],
    }),
    unit("unit-report", "报表导出", "go-web", "1.26", {
      current_version: 3, latest_version: 4, busy: true, activation: { version: 4, state: "building", at: iso(32000), build: run("b-report", 1, 32000) },
      versions: [version(4, { note: "导出加上筛选", profile: "go-web", profile_version: "1.26", ready_at: undefined, outcome: undefined, result: undefined, created_at: iso(40000) }), version(3, { note: "按周汇总", profile: "go-web", profile_version: "1.26", current: true }), version(2), version(1, { base: 0, source: "new" })],
    }),
    unit("unit-tickets", "工单看板", "node-web", "24", { current_version: 12, latest_version: 12, started_at: iso(2 * HOUR), builds: false }),
    unit("unit-quotes", "行情抓取", "python-web", "3.11", { current_version: 2, latest_version: 2, state: "failed", running: false, builds: false, started_at: undefined, last_error: { code: "SERVICE_OUT_OF_MEMORY", message: "the service ran out of memory", details: { memory_mib: 512, restarts: 5 } } }),
    unit("unit-legacy", "旧版接口", "python-web", "3.11", { current_version: 5, latest_version: 5, state: "stopped", running: false, builds: false, started_at: undefined }),
  ];
}

/**
 * What a service used over the last hour, a reading every five seconds, as the
 * main process keeps them for the curves (webservice.UsageHistory). Memory goes
 * from one figure to another in MiB, with a little noise that is nil at the
 * last reading (so the overview says 236 / 512 MB); `end` is how long ago the
 * last one was, for a service that stopped.
 */
function readings(shape, at) {
  const { minutes = 60, end = 0, memory = [200, 236], limit = 512, cpu = 12, pids = 31, generation = 3 } = shape;
  const count = Math.round(minutes * 12), last = Math.floor((at - end) / 5000) * 5000, out = [];
  for (let back = count; back >= 0; back--) {
    const wave = Math.sin(back / 7) * 0.5 + Math.sin(back / 3.1) * 0.3, spike = back % 97 === 50 || back % 151 === 120 ? 1 : 0;
    out.push({
      at: last - back * 5000, generation, cpu_percent: Math.max(1, cpu + wave * 2 + spike * 14),
      memory_bytes: Math.round((memory[1] - (memory[1] - memory[0]) * (back / Math.max(1, count)) + wave * 2) * MIB), memory_limit_bytes: limit * MIB,
      pids: Math.round(pids + wave + spike * 6), pids_limit: 128,
    });
  }
  return out;
}
/** The readings of the services of board 50: one near its memory limit and still going up, one stopped at it, one stopped long ago. */
const USAGE = {
  "unit-tickets": { memory: [200, 440] },
  "unit-quotes": { minutes: 20, end: 3 * MIN, memory: [420, 511], cpu: 30 },
  "unit-legacy": null,
};

const site = (id, name, extra = {}) => ({
  service_id: id, generation: 1, revision: 1, state: "ready", name, slot_name: id, lease_id: `lease-${id}`, profile: "python-web", project_root: "site", lease_expires_at: iso(-23 * HOUR - 20 * MIN), updated_at: iso(MIN), created_at: iso(HOUR),
  spec: { name: id, project_root: "site", profile: "python-web", version: "3.11", start_argv: ["python3", "app.py"], health_path: "/" }, last_health_check: { checked_at: iso(4000), relative_path: "/", upstream_status: 200, result: "ok" }, ...extra,
});
const boardSite = () => site("preview", "页面预览");

const FILES = {
  "pogo-web.json": JSON.stringify(MANIFEST_JAVA, null, 2), "README.md": "# 扩线原料\n\n给一个 IOC 查上下游。\n", ".env.example": "EXPAND_DATA_DIR=/data\nEXPAND_MCP_TOKEN=\n",
  "web/pom.xml": "<project>\n  <artifactId>expand-mcp</artifactId>\n</project>\n",
  "web/src/main/java/app/UploadController.java": "package app;\n\npublic class UploadController {\n    String save(String name) {\n        return name;\n    }\n}\n",
  "web/src/main/java/app/store/DataDir.java": "package app.store;\n\npublic class DataDir {\n}\n",
  "frontend/index.html": "<!doctype html>\n<title>扩线</title>\n", "frontend/app.js": "console.log(1);\n", "docs/使用说明.md": "说明\n",
};
const fileRow = (path, text) => ({ path, size: Buffer.byteLength(text), executable: false, text: true, sha256: "0".repeat(64), modified_at: iso(DAY) });
const LOG = [
  "10:12:01 换上 v7.0.0，开始启动", "10:12:02 EXPAND_MCP_TOKEN=••••••", "10:12:03 Tomcat initialized with port 8080 (http)", "10:12:04 Started ExpandMcpApplication in 2.4 seconds",
  "10:12:05 健康检查 GET /health → 200", "10:15:41 POST /mcp tools/call exp_enrich 182 ms", "10:15:44 WARN 上游 geo 超时，按空结果返回", "10:16:02 POST /mcp tools/call exp_enrich 96 ms",
  "10:21:37 ERROR 上传失败：文件名里没有扩展名", "10:21:37   at UploadController.save(UploadController.java:42)", "10:24:10 POST /api/upload 200 31 ms",
].join("\n") + "\n";
/**
 * A long log, `count` lines of a service that serves requests for a while, numbered "#0001" on: now and then a warning,
 * an error with its stack, and colours as a console prints them (for looking at a log read from its end, 12-05).
 */
function longLog(count) {
  const E = "\u001b", out = [];
  for (let n = 1; n <= count; n++) {
    const at = new Date(Date.UTC(2026, 11, 5, 1, 0, 0) + n * 1700).toISOString().slice(11, 23), no = `#${String(n).padStart(4, "0")}`;
    if (n === 1) out.push(`${at}  INFO 1 --- [main] app.ExpandMcpApplication : Started ExpandMcpApplication in 2.4 seconds ${no}`);
    else if (n % 97 === 0) out.push(`${at} ${E}[31mERROR${E}[0m 1 --- [nio-8080-exec-${n % 9}] app.UploadController : 上传失败：文件名里没有扩展名 ${no}`, `\tat app.UploadController.save(UploadController.java:42)`);
    else if (n % 41 === 0) out.push(`${at}  ${E}[33mWARN${E}[0m 1 --- [geo-client] app.GeoClient : 上游 geo 超时，按空结果返回 ${no}`);
    else out.push(`${at}  INFO 1 --- [nio-8080-exec-${n % 9}] app.McpController : POST /mcp tools/call exp_enrich ${80 + (n * 37) % 160} ms ${no}`);
  }
  return out.join("\n") + "\n";
}
const PATCH = "--- a/web/src/main/java/app/store/DataDir.java\n+++ b/web/src/main/java/app/store/DataDir.java\n@@ -1,4 +1,9 @@\n package app.store;\n \n-public class DataDir {\n+import java.nio.file.Path;\n+\n+public class DataDir {\n+    static Path of() {\n+        return Path.of(System.getenv(\"EXPAND_DATA_DIR\"));\n+    }\n }\n";

const PROFILES = [{ profile: "java-web", version: "17", build: true }, { profile: "java-web", version: "21", build: false }, { profile: "go-web", version: "1.26", build: true }, { profile: "python-web", version: "3.11", build: false }, { profile: "node-web", version: "24", build: false }];
const LIMITS = { package_bytes: 200 * 2 ** 20, unpacked_bytes: 2 ** 30, files: 20000, edit_bytes: 8 * 2 ** 20 };

/** A version an Agent made, waiting for the owner: what it changes against the version in use, and how its tests went. */
const request = (version, extra = {}) => ({ id: `wr_${version}`, state: "pending", service_version: version, based_on: version - 1, current_version: version - 1, files: { added: 1, modified: 2, deleted: 0 }, changes: [{ path: "web/src/main/java/app/store/DataDir.java", status: "modified" }, { path: "web/RetryPolicy.java", status: "added" }], message: "修掉上传接口的空指针", agent: "", session: "s1", tests: { state: "succeeded", passed: 14, failed: 0, skipped: 0 }, created_at: iso(60000), created_by: "", ...extra });
/** A service whose Agent is gone. */
const leftOver = (id, name, extra = {}) => unit(id, name, "python-web", "3.11", { agent: "ag-gone", detached: true, builds: false, ...extra });
const BUILD_LOG = { 1: "[INFO] Scanning for projects...\n[INFO] Building expand-mcp\n[INFO] BUILD SUCCESS\n", 2: "[INFO] Tests run: 14, Failures: 0\n[INFO] BUILD SUCCESS\n" };

/**
 * Answers the Web services requests of every page of `target` (a page or a
 * context). `ready: false` is an older platform, which keeps conversations' own
 * services only; `units: null` a server that has no such route yet; `builds:
 * false` one that has no routes for a service's builds; `off: true` a
 * deployment without Web services.
 */
async function install(target, options = {}) {
  const state = {
    units: options.units === undefined ? boardUnits() : options.units, sites: options.sites || [], ready: options.ready !== false, off: !!options.off, quota: options.quota || { current: 5, limit: 20 },
    calls: [], failures: [], imports: new Map(), logText: options.log || LOG, logTail: options.logTail !== false, next: 100, delay: options.delay || 0,
    configs: new Map(), check: options.check, runs: new Map(), builds: options.builds !== false, requests: new Map(Object.entries(options.requests || {})),
    backups: new Map(Object.entries(options.backups || {})), restores: new Map(Object.entries(options.restores || {})), restoreTakes: options.restoreTakes ?? 1500, data: options.data !== false,
    usage: { ...USAGE, ...(options.usage || {}) }, measured: options.measured !== false,
  };
  /** The curves' readings after `since` (webservice.UsageHistory): none for a service that has not run in the last hour. */
  const history = (id, running, since) => {
    const shape = state.usage[id] === undefined ? (running ? {} : null) : state.usage[id];
    const points = state.measured && shape ? readings(shape, now()).filter((p) => p.at > since) : [];
    return { service_id: id, measured: state.measured, running, interval_seconds: 5, keep_seconds: 3600, points };
  };
  // Opening a saved service in the workspace makes its copy available to this conversation.
  const copies = new Map();
  const inCopy = (path, root) => path.split("/").includes(root);
  // The Agent whose page asks: a unit is on it unless it says otherwise.
  let here = "";
  const unitOf = (id) => (state.units || []).find((u) => u.id === id);
  const siteOf = (id) => state.sites.find((s) => s.service_id === id);
  const requestsOf = (u) => state.requests.get(u.id) || [];
  // A unit says what its newest version is called where that version was given a name (the server's
  // latest_version_label): the page counts the next one of the day on from it.
  const newestLabel = (u) => ((u.versions || []).find((v) => v.number === u.latest_version) || {}).label;
  const view = (u) => { const { versions: _versions, ...rest } = u; return { ...rest, ...(newestLabel(u) ? { latest_version_label: newestLabel(u) } : {}), agent: u.agent || here, pending_requests: requestsOf(u).filter((r) => r.state === "pending").length }; };
  const runsOf = (u) => {
    if (!state.runs.has(u.id)) state.runs.set(u.id, u.builds ? versionsOf(u).filter((v) => v.outcome).map((v) => madeBy(v, now() - Date.parse(v.created_at))) : []);
    const list = state.runs.get(u.id), going = u.activation && u.activation.build;
    if (going && !list.some((r) => r.build_id === going.build_id)) list.unshift(Object.assign(going, { service_version: u.activation.version }));
    return list;
  };
  const versionsOf = (u) => u.versions || (u.versions = Array.from({ length: u.latest_version }, (_, i) => version(u.latest_version - i, { profile: u.profile, profile_version: u.profile_version, builds: u.builds, result: undefined })));
  const refusal = (code, message, details) => ({ error: `${code}: ${message}`, code, message, ...(details ? { details } : {}) });
  const configOf = (u) => {
    if (!state.configs.has(u.id)) state.configs.set(u.id, {
      env: { EXPAND_DATA_DIR: { value: "/data", own: false, manifest: "/data" } },
      secrets: u.id === "unit-expand" ? { EXPAND_MCP_TOKEN: { set: true, declared: true, updated_at: iso(5 * DAY) }, GEO_API_KEY: { set: false, declared: true } } : {},
      own: {},
    });
    return state.configs.get(u.id);
  };
  const configView = (u) => {
    const c = configOf(u);
    const defaults = { cpus: 1, memory_mib: 512, pids: 128, start_timeout_seconds: 120 }, limits = { cpus: 2, memory_mib: 2048, pids: 512, start_timeout_seconds: 300 }, requested = u.id === "unit-expand" ? { cpus: 1, memory_mib: 768 } : {};
    return {
      name: u.name, version: u.current_version, health: "/health", env: Object.entries(c.env).map(([name, v]) => ({ name, value: v.value, own: v.own, ...(v.manifest !== undefined ? { manifest: v.manifest } : {}) })),
      secrets: Object.entries(c.secrets).map(([name, s]) => ({ name, ...s })), platform_env: ["HOST", "PORT", "POGO_DATA_DIR", ...(u.profile === "java-web" ? ["SERVER_PORT"] : [])],
      resources: { own: c.own, requested, defaults, effective: { ...defaults, ...requested, ...c.own }, running: { ...defaults, ...requested, ...c.own }, limits, ignored: [] },
      egress_requested: [], notes: [], restart_required: !!c.restart, swap_when_tested: !!c.swap,
    };
  };

  async function answer(route) {
    const request = route.request(), url = new URL(request.url()), method = request.method(), path = url.pathname;
    const raw = request.postData();
    let body; try { body = raw ? JSON.parse(raw) : undefined; } catch { body = undefined; }
    state.calls.push({ method, path: path + url.search, body });
    here = (/\/(?:agents|a)\/([^/?]+)/.exec(request.frame().url()) || [])[1] || here;
    const json = (value, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(value) });
    const no = (status, code, message = "refused", details) => json(refusal(code, message, details), status);
    const failure = state.failures.find((f) => f.pattern.test(`${method} ${path}`));
    if (failure) { state.failures.splice(state.failures.indexOf(failure), 1); return failure.abort ? route.abort() : no(failure.status, failure.code, failure.message, failure.details); }
    if (state.delay) await new Promise((resolve) => setTimeout(resolve, state.delay));

    const copyRoute = path.match(/^\/api\/sessions\/([^/]+)\/web-service-copy$/);
    if (copyRoute) {
      const copy = copies.get(copyRoute[1]);
      return json(copy && inCopy(url.searchParams.get("panel_path") || "", copy.project_root) ? copy : { found: false });
    }
    const units = path.match(/^\/api\/web-units(?:\/([^/]+))?(?:\/(.*))?$/);
    if (units) {
      if (state.off) return no(503, "FEATURE_DISABLED", "not configured");
      if (state.units === null) return route.fulfill({ status: 404, contentType: "text/plain", body: "404 page not found" });
      const [, id, rest = ""] = units;
      if (!id) {
        if (method === "GET") return json({ units: state.units.map(view), quota: state.quota, platform: { ready: state.ready, ...(state.ready ? {} : { reason: "FEATURE_UNAVAILABLE" }), profiles: PROFILES, limits: LIMITS } });
        const created = unit(`unit-${state.next++}`, body.name, body.profile, body.version, { agent: body.agent, state: "stopped", running: false, generation: 0, service_id: "", started_at: undefined, versions: [version(1, { base: 0, source: "new", modified: 0, files: 4, profile: body.profile, profile_version: body.version, result: undefined, outcome: undefined, ready_at: undefined })] });
        state.units.push(created);
        return json(view(created), 201);
      }
      if (id === "import") {
        const [token, what] = rest.split("/");
        if (!token && method === "POST") {
          const found = state.check ? state.check({ unit: url.searchParams.get("unit"), bytes: (request.postDataBuffer() || Buffer.alloc(0)).length }) : null;
          if (!found) return no(422, "PACKAGE_REJECTED", "refused", { problems: [{ code: "PATH_OUTSIDE", file: "../../etc/passwd", message: "outside" }] });
          const key = `tok${state.next++}`;
          state.imports.set(key, found);
          return json({ token: key, expires_at: iso(-20 * MIN), ...found });
        }
        if (method === "DELETE") { state.imports.delete(token); return route.fulfill({ status: 204 }); }
        if (what === "confirm") {
          const found = state.imports.get(token);
          if (!found) return no(410, "IMPORT_EXPIRED", "gone");
          if (body.mode === "update" && found.unit) {
            const u = unitOf(found.unit.id);
            u.latest_version++; versionsOf(u).unshift(version(u.latest_version, { base: found.base || 0, source: "import", note: "", modified: (found.changes || []).length, ready_at: undefined, result: undefined, outcome: undefined, created_at: iso(0) }));
            if (body.start) Object.assign(u, { busy: true, activation: { version: u.latest_version, state: "building", at: iso(0), build: run(`b${state.next++}`, 0, 0) } });
            return json({ ...view(u), version: u.latest_version, created: false, unchanged: false });
          }
          const made = unit(`unit-${state.next++}`, body.name, found.profile, found.profile_version, { state: "stopped", running: false, generation: 0, service_id: "", started_at: undefined, versions: [version(1, { base: 0, source: "import", modified: 0, files: found.files, result: undefined, outcome: undefined, ready_at: undefined })] });
          if (body.start) Object.assign(made, { busy: true, activation: { version: 1, state: "building", at: iso(0), build: run(`b${state.next++}`, 0, 0) } });
          state.units.push(made);
          return json({ ...view(made), version: 1, created: true, unchanged: false }, 201);
        }
      }
      const u = unitOf(id);
      if (!u) return no(404, "NOT_FOUND", "no such service");
      if (!rest) {
        if (method === "DELETE") { state.units = state.units.filter((other) => other !== u); return route.fulfill({ status: 204 }); }
        if (method === "PATCH") Object.assign(u, { agent: body.agent, detached: false });
        return json(view(u));
      }
      const parts = rest.split("/");
      switch (parts[0]) {
        case "workspace": {
          if (parts[1] !== "open" || !body?.session_id || !body?.operation_id) return no(400, "INVALID_ARGUMENT");
          const root = "copy-" + id;
          const copy = { found: true, service_id: id, name: u.name, project_root: root, panel_path: root, based_on: u.latest_version,
            latest_version: u.latest_version, changed_count: 0, can_activate: true };
          copies.set(body.session_id, copy);
          return json(copy);
        }
        case "editors": return json({ revision: 0, available: [], editors: [] });
        case "data": {
          // The unit line's 2.2: a service's data apart from its versions, at most five backups. `data: false` is a server from before.
          if (!state.data) return route.fulfill({ status: 404, contentType: "text/plain", body: "404 page not found" });
          const kept = state.backups.get(u.id) || [], limit = 5;
          state.backups.set(u.id, kept);
          const made = (kind) => ({ id: `bak_${state.next++}`, kind, generation: u.generation, files: 12, bytes: 34567, digest: "sha256:ab", created_at: iso(0), skipped: 0, skipped_names: [] });
          if (parts[1] === "backups" && !parts[2]) {
            if (method === "GET") return json({ backups: kept, limit, ...(state.restores.has(u.id) ? { restore: state.restores.get(u.id) } : {}) });
            const backup = made("uploaded"); kept.unshift(backup);
            return json({ backup }, 201);
          }
          if (parts[1] === "backup") {
            if (!u.generation) return no(409, "NO_DATA", "it never ran");
            if (kept.length >= limit) return no(409, "QUOTA_EXCEEDED", "full", { oldest: kept[kept.length - 1].id, limit });
            const backup = made("made"); kept.unshift(backup);
            return json({ state: "done", operation_id: body.operation_id, backup }, 201);
          }
          if (parts[1] === "backups") {
            const found = kept.find((b) => b.id === decodeURIComponent(parts[2]));
            if (method === "DELETE") { if (found) kept.splice(kept.indexOf(found), 1); return route.fulfill({ status: 204 }); }
            if (!found) return no(404, "BACKUP_NOT_FOUND", "no such backup");
            return route.fulfill({ status: 200, contentType: "application/x-tar", headers: { "Content-Disposition": `attachment; filename="data.tar"; filename*=UTF-8''${encodeURIComponent(`${u.name}-data-20261126.tar`)}` }, body: "tar" });
          }
          if (parts[1] === "restore") {
            const found = kept.find((b) => b.id === body.backup_id);
            if (!found) return no(404, "BACKUP_NOT_FOUND", "no such backup");
            // What it holds now is kept first; one that ran starts again on its version, one that did not stays stopped.
            const before = made("replaced"); kept.unshift(before);
            const record = { service_id: u.service_id, operation_id: body.operation_id, backup_id: found.id, previous_id: before.id, state: "restoring", created_at: iso(0) };
            state.restores.set(u.id, record);
            const ran = u.running, was = u.state;
            Object.assign(u, { state: "stopping", phase: "restoring", running: false });
            setTimeout(() => {
              Object.assign(record, { state: "restored", finished_at: iso(0), started: ran });
              Object.assign(u, { phase: "", state: ran ? "ready" : was, running: ran, ...(ran ? { generation: u.generation + 1, started_at: iso(0) } : {}) });
            }, state.restoreTakes);
            return json({ ...view(u), restore: record }, 202);
          }
          return no(404, "NOT_FOUND", "no such route");
        }
        case "builds": {
          if (!state.builds) return route.fulfill({ status: 404, contentType: "text/plain", body: "404 page not found" });
          const list = runsOf(u), found = list.find((r) => r.build_id === parts[1]);
          if (parts.length === 1) return json({ builds: list });
          if (!found) return no(404, "BUILD_NOT_FOUND", "no such build");
          if (parts[2] === "logs") {
            const text = (found.state === "failed" ? `[INFO] Scanning\n${found.excerpt || ""}\n` : BUILD_LOG[url.searchParams.get("step")] || ""), cursor = Number(url.searchParams.get("cursor") || 0);
            return json({ generation: 0, from_cursor: String(cursor), next_cursor: String(text.length), text: text.slice(cursor), truncated: false, eof: found.steps[Number(url.searchParams.get("step"))].state !== "running" });
          }
          if (parts[2] === "cancel") {
            Object.assign(found, { state: "cancelled", finished_at: iso(0), updated_at: iso(0), error: { code: "OPERATION_CANCELLED", message: "cancelled" } });
            for (const one of found.steps) if (one.state === "running") one.state = "cancelled";
            Object.assign(u, { busy: false, activation: undefined, failure: { code: "OPERATION_CANCELLED", message: "cancelled" } });
          }
          return json(found);
        }
        case "start": case "restart":
          Object.assign(u, { state: "ready", running: true, generation: u.generation + 1, service_id: u.service_id || `ws-${u.id}`, started_at: iso(0), last_error: undefined });
          return json(view(u));
        case "stop": Object.assign(u, { state: "stopped", running: false, started_at: undefined }); return json(view(u));
        case "open": return json({ service_id: u.service_id, generation: u.generation, grant_id: `grant-${u.id}`, preview_url: url.origin + ADDRESS(7), grant_expires_at: iso(-DAY), lease_expires_at: iso(-36500 * DAY), browser_url: null, limitations: [] });
        case "usage":
          if (parts[1] === "history") return json({ ...history(u.id, u.running, Number(url.searchParams.get("since")) || 0), service_id: u.service_id });
          return json({ service_id: u.service_id, generation: u.generation, state: u.state, running: u.running, restarts: 0, resources: { cpus: 1, memory_mib: 512, pids: 128, start_timeout_seconds: 120 }, ...(u.running ? { usage: { cpu_percent: 12, memory_bytes: 236 * 2 ** 20, memory_limit_bytes: 512 * 2 ** 20, pids: 31, pids_limit: 128, checked_at: iso(20000) } } : {}), storage: { runtime_bytes: 1, data_bytes: 48 * 2 ** 20, owner_data_bytes: 48 * 2 ** 20, checked_at: iso(60000) }, source: { versions: versionsOf(u).length, bytes: 9 * 2 ** 20 } });
        case "logs": {
          const all = state.logText, ended = !u.running || url.searchParams.get("start") === "previous", lines = Number(url.searchParams.get("tail") || 0);
          if (!lines || !state.logTail) {
            // From the beginning, a page at a time, as every runner reads it.
            const cursor = Number(url.searchParams.get("cursor") || 0), end = Math.min(all.length, cursor + Number(url.searchParams.get("limit_bytes") || 16384));
            return json({ generation: u.generation, from_cursor: String(cursor), next_cursor: String(end), text: all.slice(cursor, end), truncated: false, eof: ended && end === all.length });
          }
          // From the end, as a runner with log-tail reads it (webservice/docker_runner_runs.go): whole lines, at most a
          // page, back from a cursor; what follows a cursor where it fits on a page, else the end again.
          const limit = Number(url.searchParams.get("limit_bytes") || 16384), cursor = url.searchParams.get("cursor"), before = url.searchParams.get("before");
          const startOf = (end) => {
            let start = end;
            for (let n = 0; n < lines && start > 0; n++) start = start > 1 ? all.lastIndexOf("\n", start - 2) + 1 : 0;
            if (end - start <= limit) return start;
            const line = all.indexOf("\n", end - limit) + 1;
            return line > 0 && line < end ? line : end - limit;
          };
          const tail = (start, end, from = String(start)) => json({ generation: u.generation, from_cursor: from, next_cursor: String(end), text: all.slice(start, end), truncated: false, eof: ended && end === all.length, tail: true, ...(start ? { before_cursor: from } : {}) });
          if (before) return tail(startOf(Number(before)), Number(before));
          if (cursor && all.length - Number(cursor) <= limit) return tail(Number(cursor), all.length, cursor);
          return tail(startOf(all.length), all.length);
        }
        case "config":
          if (method === "PATCH") {
            const c = configOf(u);
            if (body.name) u.name = body.name;
            for (const [name, value] of Object.entries(body.env || {})) { if (value === null) { if (c.env[name] && c.env[name].manifest !== undefined) c.env[name] = { value: c.env[name].manifest, own: false, manifest: c.env[name].manifest }; else delete c.env[name]; } else c.env[name] = { ...(c.env[name] || {}), value, own: true }; }
            for (const [name, value] of Object.entries(body.resources || {})) { if (value === null) delete c.own[name]; else c.own[name] = value; }
            if (body.swap_when_tested !== undefined) c.swap = !!body.swap_when_tested;
            const restarted = u.running && !!(body.env || body.resources);
            if (restarted) u.generation++;
            return json({ ...configView(u), restarted });
          }
          return json(configView(u));
        case "secrets": {
          const c = configOf(u), name = decodeURIComponent(parts[1]), declared = !!(c.secrets[name] && c.secrets[name].declared);
          if (method === "PUT") c.secrets[name] = { set: true, declared, updated_at: iso(0) };
          else if (declared) c.secrets[name] = { set: false, declared }; else delete c.secrets[name];
          return json({ name, ...(c.secrets[name] || { set: false, declared: false }), restart_required: u.running });
        }
        case "requests": {
          // The Agent that proposed is the one the service is on.
          const list = requestsOf(u), asked = (r) => ({ ...r, agent: r.agent || u.agent || here });
          if (parts.length === 1) return json({ requests: list.filter((r) => !url.searchParams.get("state") || r.state === url.searchParams.get("state")).map(asked) });
          const found = list.find((r) => r.id === decodeURIComponent(parts[1]));
          if (!found) return no(404, "NOT_FOUND", "no such request");
          if (found.state !== "pending") return no(409, "REQUEST_DECIDED", "decided", { state: found.state });
          Object.assign(found, { state: parts[2] === "accept" ? "accepted" : "declined", decided_at: iso(0), decided_by: "" });
          if (parts[2] === "accept") Object.assign(u, { busy: true, activation: { version: found.service_version, state: "building", at: iso(0), build: run(`b${state.next++}`, 0, 1000) } });
          return json({ ...view(u), request: asked(found) });
        }
        case "export": {
          // The unit line's 2.1: a delivery is made of the version's kept build; one with builds and none kept has nothing to deliver.
          const kind = url.searchParams.get("kind") || "source", n = url.searchParams.get("version"), v = versionsOf(u).find((x) => x.number === Number(n));
          if (kind === "delivery" && u.builds && v && !v.result) return no(409, "NO_RESULT", "no result", { service_version: Number(n) });
          return route.fulfill({ status: 200, contentType: "application/zip", headers: { "Content-Disposition": `attachment; filename="service-${(v && v.label) || `v${n}.0.0`}-${kind}.zip"; filename*=UTF-8''${encodeURIComponent(`${u.name}-${(v && v.label) || `v${n}.0.0`}-${kind}.zip`)}` }, body: "PK" });
        }
        case "versions": {
          const list = versionsOf(u).map((v) => ({ ...v, current: v.number === u.current_version }));
          if (parts.length === 1) {
            if (method === "POST") {
              if (body.base !== u.latest_version) return no(409, "VERSION_STALE", "stale", { base: body.base, latest: u.latest_version, changed: ["README.md"] });
              u.latest_version++;
              const made = version(u.latest_version, { source: "edit", note: body.note, modified: body.files.length, ready_at: undefined, result: undefined, outcome: undefined, created_at: iso(0) });
              versionsOf(u).unshift(made);
              return json({ ...made, current: false }, 201);
            }
            return json({ versions: list, current_version: u.current_version, latest_version: u.latest_version });
          }
          const v = list.find((other) => other.number === Number(parts[1]));
          if (!v) return no(404, "NOT_FOUND", "no such version");
          if (!parts[2]) return json({ ...v, manifest: u.profile === "java-web" ? MANIFEST_JAVA : { ...MANIFEST_PLAIN, profile: u.profile, version: u.profile_version }, changes: v.number > 1 ? [{ path: "web/src/main/java/app/store/DataDir.java", status: "modified" }] : Array.from({ length: v.files }, (_, i) => ({ path: `src/File${i + 1}.java`, status: "added" })) });
          if (parts[2] === "files") {
            const asked = url.searchParams.get("path");
            if (asked) return FILES[asked] === undefined ? no(404, "NOT_FOUND", "no such file") : json({ ...fileRow(asked, FILES[asked]), version: v.number, content: FILES[asked], binary: false, too_big: false });
            return json({ version: v.number, digest: v.digest, files: Object.entries(FILES).map(([p, text]) => fileRow(p, text)) });
          }
          if (parts[2] === "diff" && !url.searchParams.get("path")) return json({ version: v.number, base: Number(url.searchParams.get("base")) || v.base || v.number - 1, changes: [{ path: "web/src/main/java/app/store/DataDir.java", status: "modified" }, { path: "web/RetryPolicy.java", status: "added" }] });
          if (parts[2] === "diff") return json({ version: v.number, base: Number(url.searchParams.get("base")) || v.base || v.number - 1, changes: [], path: url.searchParams.get("path"), patch: PATCH, added: 5, removed: 1 });
          if (parts[2] === "activate") {
            if (u.activation) return no(409, "UNIT_BUSY", "busy");
            if (u.builds && !v.result) Object.assign(u, { busy: true, activation: { version: v.number, state: "building", at: iso(0), build: run(`b${state.next++}`, 0, 1000) } });
            else Object.assign(u, { current_version: v.number, generation: u.generation + 1, state: "ready", running: true, started_at: iso(0) });
            return json(view(u));
          }
          if (parts[2] === "copy" && method === "POST") {
            // What version N holds, as the newest version (the unit line's 10.1): nothing is put into use, its build comes along.
            if (body.base && body.base !== u.latest_version) return no(409, "VERSION_STALE", "stale", { base: body.base, latest: u.latest_version, changed: [] });
            const newest = list.find((other) => other.number === u.latest_version);
            if (newest && newest.digest === v.digest) return no(409, "NO_CHANGES", `version ${v.number} holds what the newest version holds`);
            u.latest_version++;
            const made = version(u.latest_version, { source: "copy", note: body.note === undefined ? `以 ${v.label || `v${v.number}.0.0`} 为准` : body.note, ...(body.label ? { label: body.label } : {}), base: u.latest_version - 1, modified: 2, digest: v.digest, result: v.result, build_id: v.build_id, ready_at: undefined, outcome: undefined, created_at: iso(0) });
            versionsOf(u).unshift(made);
            return json({ ...made, current: false }, 201);
          }
        }
      }
      return no(404, "NOT_FOUND", "no such route");
    }

    const sites = path.match(/^\/api\/sessions\/([^/]+)\/web-services(?:\/([^/]+))?(?:\/(.*))?$/);
    if (!sites) return route.continue();
    if (state.off) return no(503, "FEATURE_DISABLED", "not configured");
    const [, , sid, what = ""] = sites;
    if (!sid) return method === "GET" ? json({ services: state.sites, quota: { session: { current: state.sites.length, limit: 4 }, user: { current: 6, limit: 20 }, total: { current: 9, limit: 50 } }, default_lease_seconds: 86400 }) : json({ ...state.sites[0], operation_status: "accepted" });
    const s = siteOf(sid);
    if (!s) return no(404, "NOT_FOUND", "no such service");
    const changed = (patch) => { Object.assign(s, patch, { revision: s.revision + 1, updated_at: iso(0) }); return json({ ...s, operation_id: body && body.operation_id, operation_status: "completed" }); };
    if (!what) { if (method === "DELETE") { state.sites = state.sites.filter((other) => other !== s); return route.fulfill({ status: 204 }); } return json(s); }
    switch (what.split("/")[0]) {
      case "stop": return changed({ state: "stopped" });
      case "restart": return changed({ state: "ready", generation: s.generation + 1 });
      case "renew": return changed({ lease_expires_at: iso(-body.lease_seconds * 1000) });
      case "rename": return changed({ name: body.display_name });
      case "previews": return json({ service_id: s.service_id, generation: s.generation, grant_id: `grant-${s.service_id}`, preview_url: url.origin + ADDRESS(9), grant_expires_at: s.lease_expires_at, lease_expires_at: s.lease_expires_at, browser_url: null, limitations: [] });
      case "logs": return json({ generation: s.generation, from_cursor: "0", next_cursor: "1", text: "10:00:00 serving on 8080\n", truncated: false, eof: false });
      case "builds": return json({ builds: [] });
      case "usage": return json({ ...history(s.service_id, !["stopped", "expired", "failed", "interrupted"].includes(s.state), Number(url.searchParams.get("since")) || 0) });
      case "config": {
        // What it may use: all four are put together, and a running one is started again with them.
        let restarted;
        if (method === "PUT") { s.config = { ...body }; restarted = !["stopped", "expired", "failed", "interrupted"].includes(s.state); if (restarted) s.generation++; }
        const own = s.config || {};
        return json({ service_id: s.service_id, config: own, defaults: { cpus: 1, memory_mib: 512, pids_limit: 128, start_timeout_seconds: 60 }, effective: { cpus: 1, ...own }, running: { cpus: 1, ...own }, limits: { max_cpus: 2, max_memory_mib: 2048, max_pids_limit: 512, max_start_timeout_seconds: 300 }, restart_required: false, ...(restarted !== undefined ? { restarted } : {}) });
      }
      case "keep": {
        if (!state.ready) return no(409, "FEATURE_UNAVAILABLE", "older platform");
        const kept = unit(`unit-${state.next++}`, s.name, s.profile, "3.11", { service_id: s.service_id, origin: "keep", generation: s.generation, builds: false, versions: [version(1, { base: 0, source: "keep", modified: 0, files: 3, builds: false, profile: "python-web", profile_version: "3.11", result: undefined })] });
        state.sites = state.sites.filter((other) => other !== s);
        state.units.push(kept);
        return json({ ...view(kept), warnings: options.keepWarnings || [], skipped: [] }, 201);
      }
    }
    return no(404, "NOT_FOUND", "no such route");
  }

  await target.route(/\/api\/(web-units|sessions\/[^/]+\/web-service(?:s|-copy))/, answer);
  await target.route(/\/api\/files\?path=/, (route) => {
    const path = new URL(route.request().url()).searchParams.get("path") || "";
    if (![...copies.values()].some(copy => path.split("/").pop() === copy.project_root)) return route.fallback();
    return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ path,
      entries: [{ name: "README.md", dir: false, size: 24, mtime_ms: Date.now() }], truncated: false }) });
  });
  // The page of a service itself, in the sandboxed frame it is shown in.
  await target.route(/\/_pogo\/web\/[a-f0-9]{48}\//, (route) => route.fulfill({ status: 200, contentType: "text/html; charset=utf-8", body: "<!doctype html><title>试用</title><h1>服务的首页</h1>" }));
  return {
    state, get calls() { return state.calls; }, unit: unitOf, site: siteOf,
    asked: (pattern) => state.calls.filter((c) => pattern.test(`${c.method} ${c.path}`)),
    fail(pattern, status, code, details) { state.failures.push({ pattern, status, code, details, message: code }); },
    cut(pattern) { state.failures.push({ pattern, abort: true }); },
    /** An Agent proposes another version of a service. */
    propose(id, version, extra = {}) { const u = unitOf(id); u.latest_version = Math.max(u.latest_version, version); versionsOf(u).unshift(version_(version, { source: "agent", note: extra.message || "修掉上传接口的空指针", ready_at: undefined, outcome: undefined, result: undefined, created_at: iso(0) })); state.requests.set(id, [request(version, { current_version: u.current_version, ...extra }), ...requestsOf(u)]); u.updated_at = iso(0); },
    /** The build under way goes on, as far as `at`. */
    advance(id, at) { const build = unitOf(id).activation.build; Object.assign(build, run(build.build_id, at, now() - Date.parse(build.created_at), { service_version: build.service_version })); },
    remove: () => target.unroute(/\/api\/(web-units|sessions\/[^/]+\/web-services)/, answer),
  };
}

const version_ = (...args) => version(...args);
module.exports = { install, boardUnits, boardSite, leftOver, request, unit, site, version, run, step, readings, longLog, MANIFEST_JAVA, FILES, iso, MIN, HOUR, DAY };
