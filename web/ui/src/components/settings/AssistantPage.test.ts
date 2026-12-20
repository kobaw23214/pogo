import { afterEach, describe, expect, it, vi } from "vitest";
import { defineComponent, h } from "vue";
import type { AssistantSettingsInfo } from "@/api/types";
import { openingTags } from "@/components/base/testing";
import { attr, renderWithWords, textOf } from "@/components/markupTesting";
import { setLocale } from "@/i18n";
import AssistantPage from "./AssistantPage.vue";
import { useAssistantSettings, type AssistantSettingsStore } from "./useAssistantSettings";

vi.mock("@/components/base", async original => ({
  ...(await original<typeof import("@/components/base")>()), toast: vi.fn(),
}));

const DEFAULT: AssistantSettingsInfo = { max_running: 10, default_max_running: 10, max_allowed: 100 };
const endpoint = "/api/assistant-settings";

async function openPage(info = DEFAULT, meAdmin = true) {
  await setLocale("zh-CN");
  const send = vi.fn().mockResolvedValueOnce(Response.json(info));
  vi.stubGlobal("fetch", send);
  let store!: AssistantSettingsStore;
  const html = await renderWithWords(defineComponent({
    async setup() {
      store = useAssistantSettings();
      await store.loadAssistant();
      return () => h(AssistantPage, { store, meAdmin });
    },
  }));
  expect(send).toHaveBeenCalledWith(endpoint, expect.objectContaining({ method: "GET" }));
  return { html, send, store };
}

afterEach(() => vi.unstubAllGlobals());

describe("assistant session settings", () => {
  it("shows the active limit, default and how both kinds of assistant handle capacity", async () => {
    const { html, store } = await openPage({ ...DEFAULT, max_running: 12 });
    const input = openingTags(html, "input")[0];
    expect(attr(input, "value")).toBe("12");
    expect(attr(input, "min")).toBe("1");
    expect(attr(input, "max")).toBe("100");
    expect(input).not.toContain("disabled");
    expect(textOf(html)).toContain("恢复默认");
    expect(textOf(html)).toContain("默认为 10");
    expect(textOf(html)).toContain("自动排队");
    expect(textOf(html)).toContain("「我的助理」按账号另行计数");
    expect(store.assistantDirty.value).toBe(false);
  });

  it("keeps the current limit readable without giving non-admins edit controls", async () => {
    const { html } = await openPage(DEFAULT, false);
    const input = openingTags(html, "input")[0];
    expect(attr(input, "value")).toBe("10");
    expect(input).toContain("disabled");
    expect(openingTags(html, "button")).toHaveLength(0);
    expect(textOf(html)).toContain("只有管理员可以修改");
  });

  it("checks the server bounds and rejects empty or fractional counts before sending", async () => {
    const { store, send } = await openPage({ ...DEFAULT, max_allowed: 20 });
    for (const value of ["", 0, -2, 21, 2.5]) {
      store.maxRunning.value = value;
      expect(store.invalid.value).toBe(true);
      await store.saveAssistant();
    }
    expect(send).toHaveBeenCalledTimes(1);
    expect(store.assistantDirty.value).toBe(true);
    store.discardAssistant();
    expect(store.maxRunning.value).toBe(10);
    expect(store.assistantDirty.value).toBe(false);
  });

  it("writes the selected value once and sends the actual default when resetting", async () => {
    const { store, send } = await openPage();
    for (const n of [1, 100, DEFAULT.default_max_running]) {
      store.maxRunning.value = n;
      send.mockResolvedValueOnce(Response.json({ ...DEFAULT, max_running: n }));
      const saving = store.saveAssistant();
      expect(store.assistantSaving.value).toBe(true);
      await store.saveAssistant();
      await saving;
      expect(send).toHaveBeenLastCalledWith(endpoint, expect.objectContaining({
        method: "PUT", body: JSON.stringify({ max_running: n }),
      }));
      expect(store.assistant.value?.max_running).toBe(n);
      expect(store.assistantSaving.value).toBe(false);
      expect(store.assistantDirty.value).toBe(false);
    }
    expect(send).toHaveBeenCalledTimes(4);
  });

  it("retains unsaved input on a failed write and clears the error on discard", async () => {
    const { store, send } = await openPage();
    store.maxRunning.value = 15;
    send.mockRejectedValueOnce(new Error("offline"));
    await store.saveAssistant();
    expect(store.assistantError.value).toBe("offline");
    expect(store.maxRunning.value).toBe(15);
    expect(store.assistantDirty.value).toBe(true);
    store.discardAssistant();
    expect(store.maxRunning.value).toBe(10);
    expect(store.assistantError.value).toBe("");
  });
});
