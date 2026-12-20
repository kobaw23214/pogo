import type { NotifyWebhookInput, NotifyWebhookPreset, NotifyWebhookStatus } from "@/api/types";

// The account's notification webhook as the settings show it (parity list #2;
// the server half is web/notify_webhook.go): which bots, what an address looks
// like, what the last attempt came to, and what a refusal means — in words.

type Translate = (key: string, named?: Record<string, unknown>, plural?: number) => string;

/** The presets, in the order they are offered; the generic shape only to an admin. */
export const WEBHOOK_PRESETS: readonly NotifyWebhookPreset[] = ["feishu", "dingtalk", "wecom", "generic"];

/** What a bot's address looks like, as the box's placeholder. */
export const WEBHOOK_EXAMPLES: Record<NotifyWebhookPreset, string> = {
  feishu: "https://open.feishu.cn/open-apis/bot/v2/hook/…",
  dingtalk: "https://oapi.dingtalk.com/robot/send?access_token=…",
  wecom: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=…",
  generic: "https://…",
};

/** Whether a preset signs its requests with a secret the account may give. */
export function webhookSigns(preset: NotifyWebhookPreset): boolean {
  return preset !== "wecom";
}

/** What a save sends: the address and the secret only when given anew. */
export function webhookInput(form: {
  preset: NotifyWebhookPreset;
  address: string;
  secret: string;
  clearSecret: boolean;
  kinds: { waiting: boolean; finished: boolean };
  withTitle: boolean;
}, page: { locale: string; origin: string; timeZone: string; offsetMinutes: number }): NotifyWebhookInput {
  const address = form.address.trim(), secret = form.secret.trim();
  return {
    preset: form.preset,
    ...(address ? { url: address } : {}),
    ...(secret || form.clearSecret ? { secret } : {}),
    kinds: { ...form.kinds },
    with_title: form.withTitle,
    locale: page.locale,
    origin: page.origin,
    time_zone: page.timeZone,
    utc_offset: page.offsetMinutes,
  };
}

/** Why the last one did not go, in the settings' words. */
export function webhookWhy(status: NotifyWebhookStatus, t: Translate): string {
  switch (status.problem) {
    case "unreachable": return t("notify.webhookWhyUnreachable");
    case "not_public": return t("notify.webhookWhyNotPublic");
    case "admin_only": return t("notify.webhookWhyAdminOnly"); // a generic address, its account an admin no longer
    case "rejected":
      if (status.errcode) return t("notify.webhookWhyRejectedCode", { code: status.errcode, message: status.message || "" });
      return t("notify.webhookWhyRejected", { code: status.code ?? "" });
    default: return t("notify.webhookWhyRefused");
  }
}

/** The line under the form: what came of the last attempt, or nothing before the first. */
export function webhookStatusLine(status: NotifyWebhookStatus | undefined, t: Translate, time: (ms: number) => string): string {
  if (!status?.at) return "";
  if (status.disabled) return t("notify.webhookStatusOff", { n: status.failures ?? 0 }, status.failures ?? 0);
  if (status.ok) return t("notify.webhookStatusOK", { time: time(status.at) });
  return t("notify.webhookStatusFailed", { time: time(status.at), why: webhookWhy(status, t) });
}

/** What a refused save means. The server names the rule; the page words it. */
export function webhookRefusal(code: string, preset: NotifyWebhookPreset, t: Translate): string {
  const known = ["address_missing", "address_not_https", "address_host", "address_shape", "address_port", "generic_admin_only", "secret", "webhook_off", "test_too_often", "not_configured"];
  if (known.includes(code)) return t(`notify.webhookError.${code}`, { preset: t(`notify.webhookPreset.${preset}`) });
  return t("notify.webhookError.other", { code });
}
