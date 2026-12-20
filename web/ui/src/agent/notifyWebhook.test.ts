import { beforeEach, describe, expect, it } from "vitest";
import { i18n, setLocale } from "@/i18n";
import { webhookInput, webhookRefusal, webhookSigns, webhookStatusLine, WEBHOOK_PRESETS } from "./notifyWebhook";

// The account's notification webhook as the settings show it (parity list #2).

const t = (key: string, named?: Record<string, unknown>, plural?: number) =>
  (i18n.global as unknown as { t: (k: string, n?: Record<string, unknown>, p?: number) => string }).t(key, named ?? {}, plural ?? 1);
beforeEach(() => { setLocale("zh-CN"); });

describe("what a save sends", () => {
  const page = { locale: "zh-CN", origin: "https://pogo.example.test", timeZone: "Asia/Shanghai", offsetMinutes: 480 };
  const form = { preset: "dingtalk" as const, address: "", secret: "", clearSecret: false, kinds: { waiting: true, finished: false }, withTitle: false };
  it("leaves the address and the secret out unless they are given anew: the saved ones stay", () => {
    const input = webhookInput(form, page);
    expect("url" in input).toBe(false);
    expect("secret" in input).toBe(false);
    expect(input).toMatchObject({ preset: "dingtalk", kinds: { waiting: true, finished: false }, with_title: false, origin: "https://pogo.example.test", time_zone: "Asia/Shanghai", utc_offset: 480 });
  });
  it("sends a new address and secret trimmed, and an empty secret only to clear it", () => {
    expect(webhookInput({ ...form, address: "  https://oapi.dingtalk.com/robot/send?access_token=x ", secret: " s " }, page)).toMatchObject({ url: "https://oapi.dingtalk.com/robot/send?access_token=x", secret: "s" });
    expect(webhookInput({ ...form, clearSecret: true }, page).secret).toBe("");
  });
});

describe("what the settings say", () => {
  it("offers the three bots and the generic shape, and asks for a secret where the bot signs", () => {
    expect(WEBHOOK_PRESETS).toEqual(["feishu", "dingtalk", "wecom", "generic"]);
    expect(WEBHOOK_PRESETS.filter(webhookSigns)).toEqual(["feishu", "dingtalk", "generic"]);
  });
  it("says what came of the last one, in words", () => {
    const time = () => "今天 01:25";
    expect(webhookStatusLine(undefined, t, time)).toBe("");
    expect(webhookStatusLine({ ok: true, at: 1 }, t, time)).toBe("最近一次：今天 01:25 发出去了");
    expect(webhookStatusLine({ ok: false, at: 1, problem: "rejected", errcode: 310000, message: "keywords not in content" }, t, time)).toBe("最近一次：今天 01:25 没发出去，对方拒绝了（310000：keywords not in content）");
    expect(webhookStatusLine({ ok: false, at: 1, problem: "not_public" }, t, time)).toBe("最近一次：今天 01:25 没发出去，这个地址不是公网地址");
    // A generic address whose account is an admin no longer: the server sent nothing.
    expect(webhookStatusLine({ ok: false, at: 1, problem: "admin_only" }, t, time)).toBe("最近一次：今天 01:25 没发出去，通用格式只有管理员能用");
    expect(webhookStatusLine({ ok: false, at: 1, problem: "unreachable", failures: 5, disabled: true }, t, time)).toBe("连续 5 次没发出去，已经停用。改好地址保存，或者发一条测试成功后再启用。");
  });
  it("words a refused save by the rule the server named", () => {
    expect(webhookRefusal("address_host", "feishu", t)).toBe("这不是飞书机器人的地址");
    expect(webhookRefusal("generic_admin_only", "generic", t)).toBe("通用格式只有管理员能用");
    expect(webhookRefusal("save", "wecom", t)).toBe("没能保存：save");
    setLocale("en");
    expect(webhookRefusal("address_shape", "dingtalk", t)).toBe("The address is incomplete. Copy it whole from the DingTalk bot's settings");
    expect(webhookStatusLine({ ok: false, at: 1, failures: 1, disabled: true }, t, () => "today 01:25")).toBe("Not sent 1 time in a row, so it is off. Save a corrected address, or send a test that goes through, to turn it back on.");
  });
});
