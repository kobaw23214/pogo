import { afterEach, describe, expect, it } from "vitest";
import { SUPPORTED_LOCALES, gt, setLocale } from "./index";

afterEach(() => setLocale("zh-CN"));

describe("Windows connection and one-message PC selection", () => {
  it.each(SUPPORTED_LOCALES)("%s: identifies the receiving model and live connection", locale => {
    setLocale(locale);
    const scope = gt("computer.scope", { model: "test-model-123" });
    expect(scope).toContain("test-model-123");
    expect(scope).toContain("Windows");
    const crossScope = gt("computer.crossScope", { model: "test-model-123" });
    expect(crossScope).toContain("test-model-123");
    expect(crossScope).toContain("Windows");
    expect(gt("computer.guide")).toContain("Windows");
    expect(gt("computer.stopGuide")).toContain("Pogo Dive 0.13.2");
    for (const key of ["stopGuide", "emergencyStop"]) {
      expect(gt("computer." + key)).toContain("Windows");
      expect(gt("computer." + key)).toContain("Ctrl+Alt+F10");
    }
    expect(gt("computer.desktopFusion")).not.toMatch(/^computer\./);
    expect(gt("computer.fullDesktopScope", { model: "receiver-model" })).toContain("receiver-model");
    expect(gt("computer.desktopFusionScope")).toContain("AwesomeDive");
    expect(gt("computer.desktopFusionScope")).toContain("Windows");
    expect(gt("computer.desktopOverview")).not.toMatch(/^computer\./);
    for (const key of ["desktopOverviewScope", "desktopTaskScope"]) {
      const scope = gt("computer." + key, { model: "receiver-model" });
      expect(scope).toContain("receiver-model");
      expect(scope).toContain("Windows");
    }
    expect(gt("computer.followModel", { model: "test-model" })).toContain("test-model");
    expect(gt("computer.averageMs", { ms: 421 })).toContain("421");
    expect(gt("computer.executionMs", { ms: 5378 })).toContain("5378");
    for (const key of ["checkingView", "preparingReply", "adapted", "adaptedHint", "unsupported"]) expect(gt("computer." + key)).not.toMatch(/^computer\./);
    for (const code of ["Schema", "Tools", "Thinking", "Vision", "Parameters", "Incompatible"]) {
      const cause = gt("runNotice.reason.computerModel" + code);
      expect(cause).not.toMatch(/^runNotice\./);
      expect(gt("runNotice.computerModelStep", { cause })).toContain(cause);
    }
    expect(gt("computer.samples", { n: 13 })).toContain("13");
    for (const key of ["unverifiedStop", "watch", "visionHint", "visionModel", "chooseModel", "continuous", "continuousScope", "needsModel", "noModels",
      "modelsFailed", "refreshModels", "check", "uncheck", "selectItem", "focus", "crossApp", "refreshApps", "switch_app", "keyboard", "crossHint", "foreground", "appSelection", "appsUnavailable", "noOtherApp",
      "autoHint", "list_devices", "device_info", "select_device", "connect", "managementOnline", "controlOpen", "controlIdle", "takenOver", "history", "download",
      "list_apps", "list_windows", "active_window", "launch_app", "focus_window", "fill", "fill_cells", "wait_for", "finish",
      "observe", "act", "status", "release", "appHint", "appUpgrade", "appUnavailable", "taskHint", "commandUsage", "commandUnavailable"]) {
      expect(gt("computer." + key)).not.toMatch(/^computer\./);
    }
    expect(gt("computer.appUpgrade")).toContain("0.5.0");
    expect(gt("computer.taskHint")).toContain("/computer ");
    for (const key of ["fill_cells", "taskHint"]) {
      expect(gt("computer." + key)).not.toMatch(/Excel|WPS|LibreOffice|Google Sheets/i);
    }
    expect(gt("computer.connecting")).toContain("Windows");
    expect(gt("computer.pending")).not.toContain("Windows");
  });

  it("distinguishes a per-task foreground binding from the connection and the single-message ticket", () => {
    setLocale("zh-CN");
    expect(gt("computer.fullDesktopScope", { model: "fast" })).toMatch(/fast.*所有显示器.*高权限窗口.*敏感信息.*通知.*操作权限单独校验.*连接前请移开私人内容/);
    expect(gt("computer.desktopFusionScope")).toMatch(/本机.*所有显示器.*只向模型发送当前目标窗口的画面/);
    expect(gt("computer.desktopOverviewScope", { model: "fast" })).toMatch(/目标窗口.*所有显示器.*fast.*其他应用和通知/);
    expect(gt("computer.guide")).toMatch(/配对.*Windows.*AwesomeDive.*新任务/);
    expect(gt("computer.scope", { model: "Agent" })).toMatch(/下一条消息.*Windows.*前台.*应用名.*Agent/);
    for (const key of ["scope", "desktopTaskScope", "crossScope"]) expect(gt("computer." + key, { model: "Agent" })).not.toMatch(/接管会结束/);
    expect(gt("computer.stopGuide")).toMatch(/普通键鼠输入不会自动结束任务.*旧版.*停止操作.*托盘.*Ctrl\+Alt\+F10/);
    expect(gt("computer.appHint")).toMatch(/可共享窗口.*不含窗口标题/);
    expect(gt("agentEditor.tools.groups.computer.desc")).toMatch(/私聊.*应用.*切换.*文档/);
    expect(gt("computer.autoHint")).toMatch(/哪些电脑在线.*一台.*自动选用.*多台.*名称.*自动启用实时视觉/);
    expect(gt("computer.unverifiedStop")).toMatch(/已停止.*不会自动重复.*新任务/);
    for (const key of ["guide", "scope", "desktopFusionScope", "desktopOverviewScope", "connecting", "crossHint", "autoHint"]) {
      expect(gt("computer." + key, { model: "test" })).not.toMatch(/勾选|确认权限|逐次确认|弹窗|实验|默认只读/);
    }
    expect(gt("computer.taskHint")).toContain("在支持的表格中批量填写单元格");
    expect(gt("computer.executionMs", { ms: 5378 })).toMatch(/末步已核实.*执行用时 5378 毫秒/);
    expect(gt("computer.checkingView")).toMatch(/复查画面.*只读/);
    expect(gt("computer.preparingReply")).toMatch(/生成回复.*只读/);
    expect(gt("computer.once")).toContain("下一条消息");
    expect(gt("computer.connecting")).toBe("正在连接 Windows");
    setLocale("en");
    expect(gt("computer.guide")).toMatch(/After pairing.*AwesomeDive.*Windows/);
    expect(gt("computer.scope", { model: "Agent" })).toMatch(/next message only.*Windows.*Agent/);
    expect(gt("computer.stopGuide")).toMatch(/keyboard and mouse input no longer stops tasks.*Older versions.*Stop button.*tray.*Ctrl\+Alt\+F10/);
    expect(gt("computer.connecting")).not.toContain("if prompted");
  });
});
