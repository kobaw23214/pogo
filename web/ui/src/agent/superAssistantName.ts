/**
 * The account's own assistant is named by the server, the same for every
 * account ("我的助理", web/super_assistant.go superAssistantName). A reader in
 * another language sees it in theirs, as the Studio sidebar already does;
 * any other name is the Agent's own and is shown as it is.
 */
export const SUPER_ASSISTANT_NAME = "我的助理";

export function agentDisplayName(
  agent: { name?: string; super_mine?: boolean } | null | undefined,
  t: (key: string) => string,
): string {
  const name = agent?.name?.trim() ?? "";
  return agent?.super_mine && name === SUPER_ASSISTANT_NAME ? t("superAssistant.title") : name;
}

/** Localise only the server's default session title, leaving a person's
 * chosen title and the stored value alone. */
export function sessionDisplayName(
  agent: { super_mine?: boolean } | null | undefined,
  title: string,
  t: (key: string) => string,
): string {
  return agent?.super_mine && title === SUPER_ASSISTANT_NAME ? t("superAssistant.title") : title;
}
