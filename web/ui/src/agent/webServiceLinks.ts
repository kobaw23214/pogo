import { validWebServiceId } from "@/api/webServices";
export interface WebServiceLink { present: boolean; sessionId: string | null; serviceId: string | null }
/**
 * A link of an answer to a service of the conversation on screen — the
 * `service_url` an Agent is given: /a/{agent}?c=…&web_service=ws_… — which
 * the page shows in the right column instead of loading itself again. null for
 * anything else: another Agent's page, another conversation's, another site.
 */
export function ownServiceLink(href: string, here: { origin: string; pathname: string }, sessionId: string | null | undefined): { serviceId: string; sessionId: string } | null {
  let url: URL;
  try { url = new URL(href, here.origin + here.pathname); } catch { return null; }
  if (url.origin !== here.origin || url.pathname !== here.pathname) return null;
  const link = webServiceLink(url.search);
  return link.serviceId && link.sessionId && link.sessionId === sessionId ? { serviceId: link.serviceId, sessionId: link.sessionId } : null;
}
export function webServiceLink(search: string): WebServiceLink {
  const p = new URLSearchParams(search);
  const serviceId = p.get("web_service"), sessionId = p.get("c");
  if (!p.has("web_service")) return { present: false, sessionId: null, serviceId: null };
  return { present: true, sessionId: p.getAll("c").length === 1 && validWebServiceId(sessionId) ? sessionId : null,
    serviceId: p.getAll("web_service").length === 1 && validWebServiceId(serviceId) ? serviceId : null };
}
