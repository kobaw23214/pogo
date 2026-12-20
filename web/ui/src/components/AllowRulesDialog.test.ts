import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, effectScope, h, nextTick, reactive, type Component, type Ref } from "vue";
import { renderToString } from "vue/server-renderer";
import { allowRulesOpen } from "@/agent/allowRules";
import { platformApi } from "@/api/platform";
import type { RuleGroup, RuleTest } from "@/api/types";
import { i18n, setLocale } from "@/i18n";
import { textOf } from "./markupTesting";
import Dialog from "./AllowRulesDialog.vue";
import RuleGroupList from "./rules/RuleGroupList.vue";
import RulePieces from "./rules/RulePieces.vue";

vi.mock("@/api/client", () => ({ authHeaders: () => ({}), reportRefusal: vi.fn() }));
vi.mock("vue-i18n", async original => ({ ...await original<typeof import("vue-i18n")>(), useI18n: () => i18n.global }));
vi.mock("vue", async original => ({
  ...await original<typeof import("vue")>(), onMounted: vi.fn(), onBeforeUnmount: vi.fn(),
  useSSRContext: () => ({ modules: new Set() }),
}));

const groups: RuleGroup[] = [
  { id: "g", name: "Protected", kind: "custom", effect: "deny", enabled: true, rules: [{ id: "r", kind: "regex", pattern: "^demo" }] },
  { id: "dangerous", kind: "preset", effect: "confirm", enabled: true, rules: [] },
];
const rules = (enabled?: boolean) => ({ groups, rules: [], allow_all_commands: enabled });
const scopes: ReturnType<typeof effectScope>[] = [];
interface Controller {
  allowAll: Ref<boolean | null>;
  allError: Ref<string>;
  groups: Ref<RuleGroup[]>;
  savingAll: Ref<boolean>;
  toggleAll(enabled: boolean): Promise<void>;
}

function mount() {
  const props = reactive({ agentId: "a" });
  const scope = effectScope();
  scopes.push(scope);
  const component = Dialog as unknown as { setup(p: unknown, ctx: unknown): Controller };
  const vm = scope.run(() => component.setup(props, { expose() {} }))!;
  return { props, vm };
}

beforeEach(async () => {
  await setLocale("zh-CN");
  allowRulesOpen.value = true;
});
afterEach(() => {
  for (const scope of scopes.splice(0)) scope.stop();
  allowRulesOpen.value = false;
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("allow all commands in Never ask", () => {
  it("sends only the new flag, scoped to the Agent and without editing groups", async () => {
    const fetch = vi.fn()
      .mockResolvedValueOnce(Response.json(rules(false)))
      .mockResolvedValueOnce(Response.json({ enabled: true }))
      .mockResolvedValueOnce(Response.json({ enabled: false }));
    vi.stubGlobal("fetch", fetch);
    const { vm } = mount();
    await vi.waitFor(() => expect(vm.allowAll.value).toBe(false));
    await vm.toggleAll(true);
    expect(vm.allowAll.value).toBe(true);
    await vm.toggleAll(false);
    expect(vm.allowAll.value).toBe(false);
    expect(vm.groups.value).toEqual(groups);
    expect(fetch).toHaveBeenCalledTimes(3);
    for (const [i, enabled] of [true, false].entries()) {
      const [url, request] = fetch.mock.calls[i + 1];
      expect(url).toBe("/api/apps/a/assistant/approval-rules/allow-all-commands");
      expect(request.method).toBe("PUT");
      expect(JSON.parse(request.body)).toEqual({ enabled });
    }
  });

  it("reconciles an uncertain PUT with the server including when the write took effect", async () => {
    const read = vi.spyOn(platformApi.assistant, "approvalRules")
      .mockResolvedValueOnce(rules(false)).mockResolvedValueOnce(rules(true));
    vi.spyOn(platformApi.assistant, "setAllowAllCommands").mockRejectedValue(new Error("network interrupted"));
    const { vm } = mount();
    await nextTick();
    await vm.toggleAll(true);
    expect(read).toHaveBeenCalledTimes(2);
    expect(vm.allError.value).toContain("network interrupted");
    expect(vm.allowAll.value).toBe(true);
    expect(vm.savingAll.value).toBe(false);
  });

  it("ignores a late write from a previous Agent, including while busy", async () => {
    let finish!: (result: { enabled: boolean }) => void;
    vi.spyOn(platformApi.assistant, "approvalRules").mockResolvedValue(rules(false));
    const put = vi.spyOn(platformApi.assistant, "setAllowAllCommands")
      .mockImplementation(() => new Promise(resolve => { finish = resolve; }));
    const { props, vm } = mount();
    await nextTick();
    const first = vm.toggleAll(true);
    await vm.toggleAll(true);
    expect(put).toHaveBeenCalledTimes(1);
    expect(vm.savingAll.value).toBe(true);
    expect(vm.allowAll.value).toBe(false);
    props.agentId = "b";
    await nextTick();
    finish({ enabled: true });
    await first;
    expect(vm.allowAll.value).toBe(false);
    expect(vm.savingAll.value).toBe(false);
  });

  it("waits for a pending write before reading the same Agent on reopen", async () => {
    let finish!: (result: { enabled: boolean }) => void;
    const get = vi.spyOn(platformApi.assistant, "approvalRules")
      .mockResolvedValueOnce(rules(false)).mockResolvedValueOnce(rules(true));
    vi.spyOn(platformApi.assistant, "setAllowAllCommands")
      .mockImplementation(() => new Promise(resolve => { finish = resolve; }));
    const { vm } = mount();
    await nextTick();
    const first = vm.toggleAll(true);
    allowRulesOpen.value = false;
    await nextTick();
    allowRulesOpen.value = true;
    await nextTick();
    expect(get).toHaveBeenCalledTimes(1);
    finish({ enabled: true });
    await first;
    await vi.waitFor(() => expect(vm.allowAll.value).toBe(true));
    expect(get).toHaveBeenCalledTimes(2);
  });
});

async function renderList(allowAll: boolean | null) {
  vi.useFakeTimers();
  const list = RuleGroupList as unknown as { setup(p: unknown, ctx: unknown): { result: Ref<RuleTest | null> } };
  const withResult = {
    ...list,
    setup(props: unknown, ctx: unknown) {
      const vm = list.setup(props, ctx);
      vm.result.value = { verdict: { effect: "deny", group: "g", rule: "r", presets: ["dangerous"] }, groups: [{ id: "g", matched: true, rule: "r" }] };
      return vm;
    },
  } as Component;
  const app = createSSRApp({ render: () => h(withResult, { agentId: "a", groups, command: "demo", saving: {}, allowAll, savingAll: false, allError: "" }) });
  app.component("ElSwitch", { render: () => h("button") });
  return renderToString(app.use(i18n));
}

describe("command previews", () => {
  it("hides the switch for an older server and puts it above the command field when available", async () => {
    expect(await renderList(null)).not.toContain("allow-all-commands");
    const off = await renderList(false);
    expect(off).toContain('data-testid="allow-all-commands"');
    expect(off.indexOf("allow-all-commands")).toBeLessThan(off.indexOf('data-testid="rule-try"'));
    expect(textOf(off)).toContain("不会运行");
  });

  it("states the effective full-access result while preserving original rule matches", async () => {
    const on = textOf(await renderList(true));
    expect(on).toContain("允许全部命令");
    expect(on).toContain("正在等待确认");
    expect(on).toContain("直接执行");
    expect(on).toContain("Protected");
    expect(on).toContain("^demo");
    expect(on).not.toMatch(/不会运行|哪个模式下都一样|仍要你确认/);
  });

  it("keeps a group preview consistent with the override", async () => {
    const render = (allowAll: boolean) => renderToString(createSSRApp({ render: () => h(RulePieces, {
      allowAll, rules: {}, read: { effect: "deny", plain: true, pieces: [], result: "deny" },
    }) }).use(i18n));
    expect(textOf(await render(false))).toContain("拒绝这条命令");
    const on = textOf(await render(true));
    expect(on).toContain("直接执行");
    expect(on).not.toContain("拒绝这条命令");
  });
});
