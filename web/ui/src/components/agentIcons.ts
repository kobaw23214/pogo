import type { Component } from "vue";
import { c, dot, icon, p } from "./icons/draw";
import {
  Bug, Calendar, Care, Chat, Database, Document, Globe, Lab, Lightning, Lock, Mail, Money, Music, Network,
  Picture, Places, Server, Shield, Shopping, Table, Terminal, Tool, Translate, Video,
} from "./icons/lineIcons";

/**
 * The marks an Agent can be given: drawn on its tile (AgentAvatar.vue), chosen
 * in its editor (StarterIconPicker, module "agents").
 *
 * The names are what an Agent stores and what the server accepts
 * (web/studio_look.go keeps the same list; agentIcons.test.ts holds the two
 * together). An older server keeps a name it does not know only until the
 * Agent is next saved there: it saves "spark" in its place.
 *
 * In the order the picker shows them, six to a row. The first row is the six
 * there were until 2026-12-04, drawn as they were. The other twenty-four are
 * the family's drawings of the same meanings (icons/lineIcons.ts), so a mail
 * on a tile and a mail in a menu are one drawing:
 *
 *   spark    search   pen      code     compass  chart     the first six
 *   file     table    mail     message  calendar translate writing and talking
 *   database server   terminal network  globe    bolt      systems
 *   shield   lock     bug      lab      tool     money     security, work
 *   image    music    video    map      cart     heart     everything else
 */
export const AGENT_ICONS = [
  "spark", "search", "pen", "code", "compass", "chart",
  "file", "table", "mail", "message", "calendar", "translate",
  "database", "server", "terminal", "network", "globe", "bolt",
  "shield", "lock", "bug", "lab", "tool", "money",
  "image", "music", "video", "map", "cart", "heart",
] as const;
export type AgentIcon = (typeof AGENT_ICONS)[number];

/** The icon an Agent has when it has none, or one this page does not know. */
export const DEFAULT_AGENT_ICON: AgentIcon = "spark";

export function isAgentIcon(name: string): name is AgentIcon {
  return (AGENT_ICONS as readonly string[]).includes(name);
}

/** How many tiles make one row of the picker; the arrows step by it. */
export const AGENT_ICON_COLUMNS = 6;

// The first six, as AgentAvatar.vue drew them before 2026-12-04: slightly
// smaller than the family's base shapes, the size they were made for on a tile.
const Spark = icon("AgentSpark", [p("M12 4.2c.55 3.9 2 5.35 5.9 5.9-3.9.55-5.35 2-5.9 5.9-.55-3.9-2-5.35-5.9-5.9 3.9-.55 5.35-2 5.9-5.9Z"), dot(18.6, 5.6)]);
const Search = icon("AgentSearch", [c(11, 11, 6.2), p("m15.7 15.7 4.1 4.1")]);
const Pen = icon("AgentPen", [p("M4.8 19.2 5.9 15 15.7 5.2a2.05 2.05 0 0 1 2.9 0l.2.2a2.05 2.05 0 0 1 0 2.9L9 18.1l-4.2 1.1Z"), p("m13.9 7 3.1 3.1")]);
const Code = icon("AgentCode", [p("m8.6 8.2-4 3.8 4 3.8"), p("m15.4 8.2 4 3.8-4 3.8"), p("M13.1 5.6 10.9 18.4")]);
const Compass = icon("AgentCompass", [c(12, 12, 8.1), p("m14.9 9.1-1.6 4.2-4.2 1.6 1.6-4.2 4.2-1.6Z")]);
const Chart = icon("AgentChart", [p("M4.5 19.5h15"), p("M8 16.5v-4"), p("M12 16.5V8.5"), p("M16 16.5v-6.5")]);

const DRAWINGS: Record<AgentIcon, Component> = {
  spark: Spark, search: Search, pen: Pen, code: Code, compass: Compass, chart: Chart,
  file: Document, table: Table, mail: Mail, message: Chat, calendar: Calendar, translate: Translate,
  database: Database, server: Server, terminal: Terminal, network: Network, globe: Globe, bolt: Lightning,
  shield: Shield, lock: Lock, bug: Bug, lab: Lab, tool: Tool, money: Money,
  image: Picture, music: Music, video: Video, map: Places, cart: Shopping, heart: Care,
};

/** The drawing for a name; a name this page does not know is drawn as the spark. */
export function agentIconDrawing(name: string): Component {
  return DRAWINGS[isAgentIcon(name) ? name : DEFAULT_AGENT_ICON];
}
