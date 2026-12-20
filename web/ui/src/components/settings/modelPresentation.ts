/**
 * What the Models page says about a provider: the few words at the right of
 * its row, and the sentence beside the test button. Pure — a verdict in, the
 * message key and its colour out — so every state can be tested without a
 * page.
 */
import { providerNeedsKey, type ProviderRow } from "./modelConfig";
import type { FailReason, ProviderHealth } from "./providerHealth";

/** How a state is coloured: green, amber, red, or plain secondary text. */
export type Tone = "ok" | "warn" | "bad" | "quiet";

export interface StatusView {
  tone: Tone;
  /** The message key under modelSettings. */
  key: string;
  /** Whether a dot leads the words; a state that is no verdict has none. */
  dot: boolean;
}

/**
 * The status at the right of a provider's row.
 *
 * What is known without asking comes first: a provider that reads its key
 * from a variable the server finds empty cannot work, and no request is
 * needed to say so. Otherwise it is whatever the last test found.
 */
export function providerStatus(p: ProviderRow, health: ProviderHealth): StatusView {
  // The installation's stand-in is never tested: there is nothing behind it,
  // and it says so in words (board 65).
  if (p.placeholder) return { tone: "quiet", key: "statusPlaceholder", dot: true };
  if (providerNeedsKey(p)) return { tone: "warn", key: "statusNoKey", dot: true };
  switch (health.state) {
    case "ok":
      return { tone: "ok", key: "statusOk", dot: true };
    case "auth":
      return { tone: "bad", key: "statusAuth", dot: true };
    case "fail":
      return { tone: "bad", key: "statusFail", dot: true };
    case "checking":
      return { tone: "quiet", key: "statusChecking", dot: false };
    case "unknown":
      // It answered, but has no route that lists its models (404, 405): that
      // is not "cannot connect", only nothing a free check can tell. The test
      // button, which may spend a request, is how to find out. A row not
      // saved yet still says so first.
      return { tone: "quiet", key: p.saved ? "statusNoList" : "statusNew", dot: false };
    default:
      // A row the server has not seen has had no check yet, by design.
      return { tone: "quiet", key: p.saved ? "statusUnknown" : "statusNew", dot: false };
  }
}

/**
 * A warning the server returns with a save, in the page's words: the three it
 * gives about a model name it cannot find (a model's subagent model, its
 * follow-up model, the model for images). Null for any other text, which is
 * then shown as the server wrote it.
 */
export function explainSaveWarning(text: string): { key: string; params: Record<string, string> } | null {
  // A name as Go's %q writes it: in double quotes, with \" and \\ escaped.
  const quoted = String.raw`"((?:[^"\\]|\\.)*)"`;
  const unquote = (s: string) => {
    try {
      return JSON.parse(`"${s}"`) as string;
    } catch {
      return s;
    }
  };
  const reference = new RegExp(String.raw`^model ${quoted} names (subagent_model|followup_model) ${quoted}, which is not a known model`).exec(text);
  if (reference) {
    return {
      key: reference[2] === "subagent_model" ? "warnSubagent" : "warnFollowup",
      params: { model: unquote(reference[1]), missing: unquote(reference[3]) },
    };
  }
  const vision = new RegExp(String.raw`^vision_model ${quoted} is not a known model`).exec(text);
  if (vision) return { key: "warnVision", params: { missing: unquote(vision[1]) } };
  return null;
}

const REASON_KEYS: Record<FailReason, string> = {
  dns: "failDns",
  refused: "failRefused",
  timeout: "failTimeout",
  tls: "failTls",
  certUnknown: "failCertUnknown",
  certExpired: "failCertExpired",
  certName: "failCertName",
  insecureHttp: "failInsecureHttp",
  address: "failAddress",
  http: "failHttp",
  network: "failNetwork",
};

export interface VerdictView {
  tone: Tone;
  /** The message key under modelSettings. */
  key: string;
  params: Record<string, string | number>;
  /** Set when the message is a plural: the number it counts. */
  count?: number;
  /** For a failure: the key of the reason, to be set into `{reason}`. */
  reasonKey?: string;
  /** The error in the server's own words, for a tooltip. */
  detail?: string;
}

/** The sentence beside the test button, or null while there is nothing to say. */
export function testVerdict(health: ProviderHealth): VerdictView | null {
  switch (health.state) {
    case "ok":
      return health.models === undefined
        ? { tone: "ok", key: "testOk", params: {} }
        : { tone: "ok", key: "testOkModels", params: { n: health.models }, count: health.models };
    case "auth":
      return { tone: "bad", key: "testAuth", params: { status: health.status } };
    case "fail":
      // Refused before anything was sent: not "cannot connect" (board 65).
      if (health.reason === "insecureHttp") return { tone: "bad", key: "testInsecureHttp", params: {} };
      return {
        tone: "bad",
        key: "testFail",
        params: { status: health.status ?? 0 },
        reasonKey: REASON_KEYS[health.reason],
        // The network's own words say more than "the network failed" does.
        detail: health.detail || undefined,
      };
    case "unknown":
      return { tone: "warn", key: "testUnknown", params: { status: health.status ?? 0 } };
    default:
      return null;
  }
}

/**
 * What to do next, under a test that did not go through (board 65, "测试连接
 * 的各种结果"): the second half of the sentence beside the button. Null when
 * there is nothing more to say than the verdict, and for a certificate the
 * server does not trust yet, which has a fold of its own (certHelp).
 */
export function nextStep(health: ProviderHealth): { key: string } | null {
  if (health.state === "auth") return { key: "nextAuth" };
  if (health.state !== "fail") return null;
  switch (health.reason) {
    case "certExpired": return { key: "nextCertExpired" };
    case "certName": return { key: "nextCertName" };
    case "dns": return { key: "nextDns" };
    case "refused":
    case "timeout": return { key: "nextRefused" };
    case "insecureHttp": return { key: "nextInsecureHttp" };
    default: return null;
  }
}

/** The test met a certificate the server has no root for: most likely the
 *  company's own CA, which goes in the installation's init/ca. */
export function certHelp(health: ProviderHealth): boolean {
  return health.state === "fail" && health.reason === "certUnknown";
}

/**
 * The refusal a save meets for plain http to a remote host, in the page's
 * words (board 65): the server's own is English and names a file field.
 * Null for any other text.
 */
export function explainSaveError(text: string): { key: string; params: Record<string, string> } | null {
  const plain = /provider "((?:[^"\\]|\\.)*)": base_url "(?:[^"\\]|\\.)*" is plain http to a remote host/.exec(text);
  if (plain) return { key: "insecureHttpSave", params: { name: plain[1] } };
  return null;
}
