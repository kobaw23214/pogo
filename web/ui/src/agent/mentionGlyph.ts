/** A four-point spark: the @Agent mention's mark (AgentMentionIcon.vue, and
 *  the inline composer's mention decorations, which build plain DOM). */
export const AGENT_MENTION_PATH =
  "M12 2.5l1.9 5.6a3 3 0 0 0 1.9 1.9L21.5 12l-5.7 1.9a3 3 0 0 0-1.9 1.9L12 21.5l-1.9-5.7a3 3 0 0 0-1.9-1.9L2.5 12l5.7-1.9a3 3 0 0 0 1.9-1.9z";

/** The mark as an element, for code that builds DOM by hand. */
export function agentMentionGlyph(doc: Document = document): SVGSVGElement {
  const svg = doc.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("aria-hidden", "true");
  svg.setAttribute("focusable", "false");
  const path = doc.createElementNS("http://www.w3.org/2000/svg", "path");
  path.setAttribute("d", AGENT_MENTION_PATH);
  path.setAttribute("fill", "currentColor");
  svg.appendChild(path);
  return svg;
}
