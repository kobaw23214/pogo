import { beforeEach, describe, expect, it, vi } from "vitest";
import { ref } from "vue";
import { setLocale } from "@/i18n";
import computer from "@/i18n/messages/computer";
import type { ComputerCatalog, ComputerDevice } from "@/api/client";
import { renderWithWords, textOf } from "@/components/markupTesting";
import ComputersPage from "./ComputersPage.vue";

const data = ref<ComputerCatalog>();
const failed = ref(false);
vi.mock("@/agent/computers", async importOriginal => ({
  ...await importOriginal<typeof import("@/agent/computers")>(),
  useComputerDirectory: () => ({ data, failed, loading: ref(false), refresh: vi.fn() }),
}));

const pc: ComputerDevice = {
  id: "device-secret", name: "Desk PC", capabilities: ["tree", "set_value", "image"],
  managed: true, control_connected: false, busy: false, fingerprint: "0123456789abcdefgh", state: "ready", client_version: "pogo-win/4",
};
beforeEach(() => {
  setLocale("zh-CN");
  failed.value = false;
  data.value = {
    enabled: true, windows_download: true, client_version: "0.5.0", endpoint: "https://host.test", server_fingerprint: "pin",
    devices: [
      pc, { ...pc, id: "2", busy: true, control_connected: true, name: "Busy PC",
        active: { state: "paused", session: "private-session", run: "private-run", agent: "助手", last_action: "verified" },
        history: [{ at: 1797520000000, state: "action", action: "set_value", status: "verified" }] },
      { ...pc, id: "3", name: "Offline PC", capabilities: [], state: "offline" },
      { ...pc, id: "4", name: "Locked PC", state: "locked" },
    ],
  };
});

describe("computer directory", () => {
  it("uses the Windows client name for pairing and upgrade instructions in every locale", () => {
    for (const copy of Object.values(computer.messages)) {
      expect(copy.step).toContain("AwesomeDive");
      expect(copy.step).toContain("Pogo Dive");
      expect(copy.appUpgrade).toContain("Pogo Dive");
    }
  });
  it.each([["PogoConnect", "Pogo Connect"], ["PogoDive", "Pogo Dive"], ["AwesomeDive", "AwesomeDive"]] as const)(
    "labels the actual %s installer", async (product, label) => {
      data.value!.client_product = product;
      expect(textOf(await renderWithWords(ComputersPage))).toContain(label + " 0.5.0");
    });
  it("separates paired, connected and available computers and omits private identifiers", async () => {
    const html = await renderWithWords(ComputersPage);
    const words = textOf(html);
    for (const label of ["管理在线", "控制通道已连接", "控制空闲", "全部 · 4", "在线 · 3", "可用 · 1", "助手", "已暂停", "使用中", "已锁屏", "离线",
      "可操作", "可截图", "填写文本", "已核实", "Pogo Dive", "下载 Windows x64 客户端", "0123456789AB"]) {
      expect(words).toContain(label);
    }
    expect(html).not.toMatch(/private-session|private-run|device-secret|0123456789ABCDEF/i);
    expect(html.match(/data-testid="computer-device"/g)).toHaveLength(4);
  });
  it("does not present stale devices as live when polling fails", async () => {
    failed.value = true;
    const html = await renderWithWords(ComputersPage);
    expect(html).toContain('role="alert"');
    expect(html).not.toContain('data-testid="computer-device"');
  });
  it("distinguishes explicit stop instructions from a takeover reported by an older client", async () => {
    data.value!.devices = [{ ...pc, client_version: "pogo-win/11", history: [{ at: 1797520000000, state: "stopped", status: "USER_TAKEOVER" }] }];
    const words = textOf(await renderWithWords(ComputersPage));
    expect(words).toContain("本机已接管，本次控制已结束");
    expect(words).toMatch(/0\.13\.2.*普通键鼠输入不会自动结束任务.*旧版.*停止操作.*托盘.*Ctrl\+Alt\+F10/);
  });
  it("explains the local grant and indicates old and unsupported clients individually", async () => {
    data.value!.devices = [
      pc,
      { ...pc, id: "old", client_version: "pogo-win/3" },
      { ...pc, id: "test", client_version: "pogo-win-test/4" },
      { ...pc, id: "offline", state: "offline", client_version: "pogo-win/2" },
    ];
    const words = textOf(await renderWithWords(ComputersPage));
    expect(words.match(/请升级至 Pogo Dive 0\.5\.0/g)).toHaveLength(1);
    expect(words.match(/此连接不支持应用查询/g)).toHaveLength(1);
    expect(words).toContain("不含窗口标题");
    expect(words).not.toContain("逐次确认");
    expect(words).toContain("/computer 这台电脑开着什么软件？");
  });
  it("shows the multi-app selection path only on compatible PCs and labels generic actions", async () => {
    const history = ["switch_app", "insert", "hotkey", "wheel", "watch", "focus", "check", "uncheck", "select"].map(action => ({ at: 1797520000000, state: "action", action, status: "verified" }));
    data.value!.devices = [
      { ...pc, client_version: "pogo-win/7", live_control: true, capabilities: ["tree", "image", "invoke"], history },
      { ...pc, id: "old", client_version: "pogo-win/5", live_control: true },
      { ...pc, id: "pending", client_version: "pogo-win/6", live_control: true, capabilities: ["tree", "image", "invoke"], pending_actions: 1 },
    ];
    const words = textOf(await renderWithWords(ComputersPage));
    expect(words.match(/2 至 4 个应用/g)).toHaveLength(1);
    for (const label of ["切换到已选应用", "填写文本", "键盘操作", "滚动", "等待并对比画面", "聚焦控件", "勾选复选框", "取消勾选", "选择选项"]) expect(words).toContain(label);
  });
  it("keeps v9 writable and retains unknown results in history without a receipt prompt", async () => {
    data.value!.devices = [{ ...pc, client_version: "pogo-win/9", pending_actions: 1,
      history: [{ at: 1797520000000, state: "action", action: "click", status: "unknown" }] }];
    const html = await renderWithWords(ComputersPage);
    expect(textOf(html)).toContain("可操作");
    expect(textOf(html)).toContain("结果未知");
    expect(html).not.toContain("computer-receipts");
  });
  it("offers pairing without advertising a missing installer", async () => {
    data.value = { ...data.value!, windows_download: false, devices: [] };
    const words = textOf(await renderWithWords(ComputersPage));
    expect(words).toContain("还没有配对的电脑");
    expect(words).not.toContain("下载 Windows x64 客户端");
  });
});
