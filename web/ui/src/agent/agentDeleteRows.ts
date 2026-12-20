import { formatSize } from "@/agent/fileRows";
import type { AgentDeletePreview } from "@/agent/platformTypes";

/** One line of the delete dialog's list: what, how many, and what more to say. */
export interface AgentDeleteRow {
  key: string;
  label: string;
  value: string;
  note?: string;
}

type Translate = (key: string, named?: Record<string, unknown>, plural?: number) => string;

/**
 * The delete dialog's list (AgentDeleteSummary.vue), from the server's count:
 * only what there is, in the order the deletion takes it, other accounts'
 * things counted and never named.
 */
export function agentDeleteRows(p: AgentDeletePreview, t: Translate, locale: string): AgentDeleteRow[] {
  const number = (n: number) => new Intl.NumberFormat(locale).format(n);
  const list = (items: string[]) => new Intl.ListFormat(locale, { style: "long", type: "conjunction" }).format(items);
  const out: AgentDeleteRow[] = [];
  const add = (key: string, count: number, note?: string, value?: string) => {
    if (count > 0) out.push({ key, label: t(`agentDelete.rows.${key}`), value: value ?? number(count), ...(note ? { note } : {}) });
  };
  add("sessionsMine", p.sessions_mine);
  add("sessionsOthers", p.sessions_others, t("agentDelete.accounts", { n: p.accounts_others }, p.accounts_others));
  add("workflows", p.workflows, t("agentDelete.workflowsNote"));
  add("schedules", p.schedules);
  add("sentinels", p.sentinels);
  const named = p.web_services.map(s => s.name);
  if (p.web_services_others) named.push(t("agentDelete.servicesOthers", { n: p.web_services_others }, p.web_services_others));
  add("webServices", p.web_services.length + p.web_services_others, named.length ? `${list(named)} · ${t("agentDelete.servicesData")}` : undefined);
  const rooms = [
    ...(p.rooms_dissolved ? [t("agentDelete.roomsDissolved", { n: p.rooms_dissolved }, p.rooms_dissolved)] : []),
    ...(p.rooms_left ? [t("agentDelete.roomsLeft", { n: p.rooms_left }, p.rooms_left)] : []),
  ];
  add("rooms", p.rooms_dissolved + p.rooms_left, p.rooms.length ? list(p.rooms.map(r => r.title)) : undefined, rooms.join(" · "));
  if (p.folder_files > 0 || p.folder_bytes > 0) {
    const size = formatSize(p.folder_bytes, locale);
    out.push({ key: "folder", label: t("agentDelete.rows.folder"),
      value: t(p.folder_partial ? "agentDelete.folderAtLeast" : "agentDelete.folderValue", { size, n: p.folder_files }, p.folder_files) });
  }
  return out;
}
