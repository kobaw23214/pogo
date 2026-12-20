// The administrator's side of Web services for a trial instance, which has no
// runner, no gateway and no dependency proxy: the page's requests to
// /api/web-services are answered here, inside the browser (page.route), from a
// small model. The shapes are those of pogo/web/web_services.go, web_deps.go
// and webdeps/types.go. A download is made by the browser itself and does not
// pass through here.
//
//   const fake = await install(page);
//   fake.repos, fake.cache, fake.services   the model
//   fake.calls                              every request that changes or tests something
//   fake.answers.npm = (settings) => check  what a test of a repository finds
//   fake.down = true                        the proxy does not answer
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const json = (body, status = 200) => ({ status, contentType: "application/json", body: JSON.stringify(body) });
const GB = 1024 ** 3;

const profile = (name, version) => ({ profile: name, version, run: true, build: true, default_start: ["x"] });
const LIMITS = { max_cpus: 2, max_memory_mib: 2048, max_pids_limit: 512, max_start_timeout_seconds: 300, max_services_per_user: 10, max_service_lease_seconds: 0, max_builds_per_user: 4 };
const BUILD = { cpus: 2, memory_mib: 2048, seconds: 600, disk_mib: 4096 };
const repository = (kind, over = {}) => ({ kind, url: "", file_hosts: [], allow_private: false, account: { saved: false }, ...over });

async function install(page) {
  const fake = {
    settings: { default_lease_seconds: 7200, max_per_session: 2, max_per_user: 4, max_total: 16, internal_port: 8080, cpus: 1, memory_mib: 512 },
    features: ["build", "dependencies"],
    // Board 55's four: with an account, without one, empty, not answering.
    repos: [
      repository("maven", { url: "https://maven.aliyun.com/repository/public", account: { saved: true, type: "basic" }, updated_at: "2026-11-20T00:00:00Z" }),
      repository("go", { url: "https://goproxy.cn", updated_at: "2026-11-20T00:00:00Z" }),
      repository("pypi"),
      repository("npm", { url: "https://registry.npmmirror.com", updated_at: "2026-11-20T00:00:00Z" }),
    ],
    cache: {
      bytes: 3.2 * GB, limit_bytes: 10 * GB, entries: 4123,
      kinds: [{ kind: "maven", bytes: 2 * GB, entries: 2100 }, { kind: "go", bytes: GB, entries: 1200 }, { kind: "pypi", bytes: 0, entries: 0 }, { kind: "npm", bytes: 0.2 * GB, entries: 823 }],
    },
    answers: {
      pypi: (settings) => (settings.file_hosts.includes("files.pythonhosted.org") ? { ok: true, code: "ok" } : { ok: false, code: "file-host", host: "files.pythonhosted.org", missing_hosts: ["files.pythonhosted.org"] }),
      npm: () => ({ ok: false, code: "timeout", host: "registry.npmmirror.com" }),
    },
    refuse: {},
    services: [
      { service_id: "ws_1", name: "报表导出", owner: "k1", account: "alice", unit: "wu_1", state: "ready", started_at: "2026-11-25T00:00:00Z" },
      { service_id: "ws_2", name: "工作台", owner: "k2", account: "bob", state: "ready", started_at: "2026-11-25T00:00:00Z" },
    ],
    stuck: [],
    importing: { added: 812, present: 40, kept: 3, bytes: 1.1 * GB },
    down: false,
    calls: [],
    of: (what) => fake.calls.filter((call) => call[0] === what),
  };
  const policy = () => ({ settings: fake.settings, limits: LIMITS, build_limits: BUILD, usage: { total: 1, users: {}, sessions: {} }, profiles: [], restarting: [] });
  await page.route("**/api/web-services/capabilities", (route) => route.fulfill(json({ profiles: [profile("java-web", "17"), profile("python-web", "3.11")], features: fake.features, negotiated: true, build_limits: BUILD })));
  await page.route("**/api/web-services/settings/preview", (route) => route.fulfill(json({ settings: route.request().postDataJSON(), limits: LIMITS, effects: { immediate: [], restart_required: [] }, restarts: [], over_limit: [] })));
  await page.route(/\/api\/web-services\/settings$/, (route) => {
    if (route.request().method() === "GET") return route.fulfill(json({ state: policy() }));
    fake.settings = route.request().postDataJSON();
    fake.calls.push(["settings", fake.settings]);
    return route.fulfill(json({ settings: fake.settings, effects: { immediate: [], restart_required: [] }, restarted: [] }));
  });
  // How many versions of a service are kept is no setting any more (pogo/webunit/records.go):
  // the server has no such route, and a page that asks for it is noted.
  await page.route("**/api/web-units/settings", (route) => {
    fake.calls.push(["versions", route.request().method()]);
    return route.fulfill({ status: 404, contentType: "text/plain", body: "404 page not found" });
  });
  await page.route(/\/api\/web-services\/network(\/stop)?$/, (route) => {
    if (route.request().method() === "GET") return route.fulfill(json({ services: fake.services }));
    const failed = fake.services.filter((service) => fake.stuck.includes(service.name)).map(({ service_id, name, owner, account }) => ({ service_id, name, owner, account, code: "STOP_UNCONFIRMED", message: "the runner did not confirm that it stopped" }));
    const stopped = fake.services.length - failed.length;
    fake.services = fake.services.filter((service) => fake.stuck.includes(service.name));
    fake.calls.push(["stop"]);
    return route.fulfill(json({ stopped, failed }));
  });
  await page.route(/\/api\/web-services\/dependencies/, async (route) => {
    const path = new URL(route.request().url()).pathname.replace("/api/web-services/dependencies", "");
    if (fake.down) return route.fulfill(json({ error: "the dependency proxy does not answer", code: "DEPENDENCIES_UNAVAILABLE" }, 503));
    if (!path) return route.fulfill(json({ repositories: fake.repos, cache: fake.cache }));
    const [, kind, testing] = /^\/repositories\/(\w+)(\/test)?$/.exec(path) || [];
    if (kind) {
      const body = route.request().postDataJSON();
      const saved = fake.repos.find((row) => row.kind === kind);
      if (testing) {
        fake.calls.push(["test", kind, body.settings || null]);
        await sleep(150);
        const check = { at: new Date().toISOString(), message: "", milliseconds: 150, ...(fake.answers[kind] || (() => ({ ok: true, code: "ok" })))(body.settings || saved) };
        return route.fulfill(json(check)).catch(() => {});
      }
      fake.calls.push(["save", kind, body]);
      if (fake.refuse[kind]) return route.fulfill(json({ error: "refused", code: "INVALID_REPOSITORY", details: { field: fake.refuse[kind] } }, 400));
      const account = body.account ? (body.account.type === "none" ? { saved: false } : { saved: true, type: body.account.type }) : saved.account;
      const next = repository(kind, { url: body.url, file_hosts: body.file_hosts || [], allow_private: !!body.allow_private, ...(body.sumdb ? { sumdb: body.sumdb } : {}), account: body.url ? account : { saved: false }, updated_at: new Date().toISOString() });
      fake.repos = fake.repos.map((row) => (row.kind === kind ? next : row));
      return route.fulfill(json(next));
    }
    // What builds asked for and did not get (the page lists it under the repositories): nothing, here.
    if (path === "/problems") return route.fulfill(json({ problems: fake.problems || [] }));
    if (path === "/cache/clean") { fake.calls.push(["clean", route.request().postDataJSON()]); return route.fulfill(json({ entries: 823, bytes: 0.2 * GB })); }
    if (path === "/cache/import") { fake.calls.push(["import", route.request().headers()["content-type"]]); return fake.importing.code ? route.fulfill(json({ error: "refused", code: fake.importing.code }, 409)) : route.fulfill(json(fake.importing)); }
    return route.fulfill(json({ error: "not found" }, 404));
  });
  return fake;
}

module.exports = { install };
