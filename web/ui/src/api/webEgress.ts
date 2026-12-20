// What a standing Web service may reach outside the platform
// (docs/design/web-services-egress.md §4, §5): what its manifest asks for
// (network.egress in pogo-web.json), what an administrator approved, the
// platform's main switch, and what the egress gateway logged. Only an
// administrator approves; an owner reads. A server from before has none of
// this: a service's config has no `egress`, and the routes answer 404.
import { studioRequest } from "./platform";
import { failureCode, failureDetails } from "./webServiceErrors";

/**
 * "list": only the entries; "open": anywhere, the internet and local networks alike (since 2026-12-12), with no
 * list. An open approval from before may still carry entries, which add nothing.
 */
export type EgressMode = "list" | "open";

/**
 * What an administrator approved: when, and who (an account's name). `host_ports` are the ports of this machine it may
 * reach at this machine's own addresses (since 2026-12-12), under either mode; never among `entries`. A server from
 * before has none.
 */
export interface EgressApproval { mode: EgressMode; entries: string[]; host_ports?: number[]; by: string; at: string }
/** What the generation that runs now was started with. */
export interface EgressRunning { mode: EgressMode; entries: string[]; host_ports?: number[] }

/** One service as its own page reads it (GET /api/web-units/{id}/config, `egress`). */
export interface EgressView {
  service_id: string;
  /** The platform can do it: the runner and the egress gateway are both there. */
  available: boolean;
  /** The administrator's main switch. While it is off no approval counts. */
  enabled: boolean;
  /** What network.egress of the version in use asks for, as written. */
  requested: string[];
  /** Those of them that cannot be read, as written. */
  unreadable: string[];
  /** Those of them no approval covers yet, as written. */
  pending: string[];
  /** null: it may reach nothing outside. */
  approved: EgressApproval | null;
  /** null where it does not run, or runs reaching nothing. */
  running: EgressRunning | null;
  /** What is approved now (with the switch) is not what the running generation has. */
  restart_required: boolean;
  /** The one looking is an administrator. */
  can_approve: boolean;
}

/**
 * One line that cannot be taken. `line` counts the lines sent from 1; 0 is about the whole. `field` is "host_ports" for
 * a line of the ports of this machine, and absent for one of the list.
 */
export interface EgressProblem { line: number; text?: string; code: string; message: string; suggestion?: string; field?: string }

export type EgressReason = "nowhere" | "host_port" | "platform_port" | "inside" | "not_listed" | "name_not_listed" | "sni" | "no_address" | "unknown_source" | "limit" | "unreachable" | "resolve_failed";

/** What happened to one target in one way within one minute: connections (tcp) or questions (dns). */
export interface EgressLogEntry {
  /** The start of the minute. */
  at: string;
  service_id: string;
  generation: number;
  kind: "tcp" | "dns";
  name?: string;
  address?: string;
  port?: number;
  allowed: boolean;
  /** Why not; or, where it was allowed, why it did not get through (unreachable, resolve_failed): that is not a refusal. */
  reason?: EgressReason | string;
  /** Connections made, or questions asked, in the minute; 0 for a connection kept open from before that only moved bytes in it. */
  count: number;
  bytes_out?: number;
  bytes_in?: number;
}
/** The sums of the last 24 hours, by whole hours: `since` is the hour 24 hours back, which a page does not need to say. */
export interface EgressSummary { since: string; allowed: number; denied: number; bytes_out: number; bytes_in: number }
/** The newest entries, newest first, and the sums of the last 24 hours. `available`: the egress gateway answered. */
export interface EgressLog { available: boolean; entries: EgressLogEntry[]; summary: EgressSummary }

/** A service on the administrator's card: one that asks for something, or has an approval. */
export interface EgressAdminService {
  service_id: string;
  unit: string;
  name: string;
  /** The account's key, not a name to show. */
  owner: string;
  /** The account's name. */
  account: string;
  state: string;
  requested: string[];
  unreadable: string[];
  pending: string[];
  approved: EgressApproval | null;
  running: EgressRunning | null;
  restart_required: boolean;
}
export interface EgressAdminState {
  available: boolean;
  gateway: "ok" | "unconfigured" | "down";
  enabled: boolean;
  services: EgressAdminService[];
}
/** What turning the main switch did: the services it restarted, and those it could not. */
export interface EgressSwitched {
  enabled: boolean;
  restarted: number;
  failed: { service_id: string; name: string; account: string; code: string; message: string }[];
}
/** "off" takes an approval away. `host_ports` are the ports of this machine, a line each as typed. */
export interface EgressChange { mode: "off" | EgressMode; entries: string[]; host_ports: string[]; restart: boolean }
export interface EgressSaved extends EgressAdminService { restarted: boolean; restart_error?: { code: string; message: string } }

const LOG_LIMIT = 200;
const ADMIN = "/api/web-services/egress";
const unitPath = (id: string) => `/api/web-units/${encodeURIComponent(id)}/egress/log?limit=${LOG_LIMIT}`;
const servicePath = (id: string, rest = "") => `${ADMIN}/services/${encodeURIComponent(id)}${rest}`;

/** The server writes a list with nothing in it as null. */
function listedLog(log: EgressLog): EgressLog {
  return { ...log, entries: log.entries ?? [] };
}
function listedState(state: EgressAdminState): EgressAdminState {
  return { ...state, services: (state.services ?? []).map(listedService) };
}
function listedService<T extends EgressAdminService>(service: T): T {
  return { ...service, requested: service.requested ?? [], unreadable: service.unreadable ?? [], pending: service.pending ?? [] };
}
/** A service's page has its part of the config with every list there. */
export function listedView(view: EgressView): EgressView {
  return { ...view, requested: view.requested ?? [], unreadable: view.unreadable ?? [], pending: view.pending ?? [] };
}

export const webEgressApi = {
  /** A service's own log, for its owner (an administrator's own service too). */
  unitLog: (unitId: string, signal?: AbortSignal) => studioRequest<EgressLog>("GET", unitPath(unitId), undefined, signal).then(listedLog),
  /** The main switch and the services that ask or are approved. Administrators only. */
  admin: (signal?: AbortSignal) => studioRequest<EgressAdminState>("GET", ADMIN, undefined, signal).then(listedState),
  /** Turns the main switch; running services whose reach changes with it are restarted. */
  setEnabled: (enabled: boolean) => studioRequest<EgressSwitched>("PUT", ADMIN, { enabled }).then(result => ({ ...result, failed: result.failed ?? [] })),
  /** Approves, changes or takes away what one service may reach. 422 EGRESS_INVALID names the lines (egressProblems). */
  setService: (serviceId: string, change: EgressChange) => studioRequest<EgressSaved>("PUT", servicePath(serviceId), change).then(listedService),
  /** Any service's log, for an administrator. */
  serviceLog: (serviceId: string, signal?: AbortSignal) => studioRequest<EgressLog>("GET", servicePath(serviceId, `/log?limit=${LOG_LIMIT}`), undefined, signal).then(listedLog),
};
export type WebEgressApi = typeof webEgressApi;

/** The lines a refused list names, or null where it was refused for something else. */
export function egressProblems(cause: unknown): EgressProblem[] | null {
  if (failureCode(cause) !== "EGRESS_INVALID") return null;
  const problems = failureDetails(cause).problems;
  if (!Array.isArray(problems)) return [];
  return problems.filter((problem): problem is EgressProblem => !!problem && typeof problem === "object" && typeof (problem as EgressProblem).code === "string")
    .map(problem => ({ ...problem, line: typeof problem.line === "number" ? problem.line : 0, message: typeof problem.message === "string" ? problem.message : "" }));
}
