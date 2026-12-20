import { describe, expect, it } from "vitest";
import { clickAndInspectGoal, singleClickBudget, targetClarification } from "./clarification";

describe("supplying a missing desktop target", () => {
  it.each([
    ["不是不是，是左下角的搜索框的右右边的一个文件夹。", "左下角的搜索框的右边的一个文件夹"],
    ["呃，不是，我指的是上面第二个。", "上面第二个"],
    ["右边那个", "右边那个"],
    ["是搜索框旁边的蓝色图标", "搜索框旁边的蓝色图标"],
    ["嗯，菜单下面的第二行", "菜单下面的第二行"],
    ["我说的是左下角那个", "左下角那个"],
    ["在搜索框右边", "搜索框右边"],
    ["I meant the icon to the right of the search box.", "the icon to the right of the search box"],
    ["the second one from the left", "the second one from the left"],
  ])("extracts only the target in %s", (q, target) => expect(targetClarification(q)).toBe(target));

  it.each([
    "不是右边那个", "不在左下角", "不要点右边那个", "不是那个，别点右边", "我指的不是第二个", "先不要操作",
    "不是不是，你直接退出吧。", "暂停", "说说右边那个", "右边那个是什么意思", "是不是左下角？", "是不是在右边",
    "把右边的文件夹删掉", "右边的发送按钮", "第二个确认按钮", "上方的开关", "左侧退出", "点击左下角再发送", "请打开第二个",
    "不对，左下角，接着点旁边", "‘左下角’", "输入「右边那个」", "左侧的天气还好吗", "如果是右边的呢", "换个话题", "你在做什么？",
    "that one", "Are you on the left?", "Click the one on the right", "not the top icon", "the top delete button", "the top icon and send",
    "左下角\n第二个", "左下角\u200b那个", "中间".repeat(200),
  ])("does not authorize control from %s", q => expect(targetClarification(q)).toBeUndefined());
});

describe("resolving only a prior single navigation click", () => {
  it.each([
    "就是左下角的那个文件夹，它被折叠起来了，你帮我看一下，它点一下，然后看一下打开了哪几个文件夹。",
    "就是左下角的那个文件夹，它被折叠起来了，你帮我看一下，他点一下，然后看一下打开了哪几个文件夹。",
    "就是左下角的那个文件夹，它被折叠起来了，你帮我点一下，然后看一下打开了哪几个文件夹",
    "点一下图标，然后看看打开了什么", "帮我单击菜单，看看有哪几个选项", "点一下那个文件夹", "点击左边的图标查看菜单",
    "点一下看看有哪些", "点击一下右侧的标签页", "单击文件夹看看内容", "Click the folder icon and see what opens.",
    "点一下看看打开了哪几个窗口？", "点击菜单看看有哪些？", "请单击第一项并查看详细信息",
    "Please click on the tab.", "Single-click the menu and check the list.",
  ])("recognizes %s", q => expect(clickAndInspectGoal(q)).toBe(true));

  it.each([
    "帮我看一下打开的文件夹有哪些", "点击", "点击图标？", "你是不是点了一下图标？", "我点了一下图标", "别点一下文件夹", "解释点击图标",
    "再点一下图标", "双击图标", "右键点击文件夹", "点一下图标再点一下左边", "点击菜单，然后打开第二个", "点击所有文件夹",
    "点击图标两次", "连续点击图标", "点击第二项，按下回车", "点击切换开关看看", "点击登录按钮看看", "付钱前点击图标",
    "点击图标，再把文件拖过去", "点击确认按钮看一下", "点击文件夹然后删除它", "点击清空图标看一下", "请点击上传图标",
    "点击按钮看一下是不是发送成功", "点一下退出图标看看", "点击重启图标看看", "点一下图标再把其他窗口最小化", "点一下提交并付款",
    "点一下隐藏图标，接着按键", "点一下按钮，看看重置后会怎么样", "点击‘图标’看看菜单", "点一下文件夹然后把内容复制出来",
    "Double click the icon", "Click the icon and press enter", "Click the menu and click again", "Click delete then check", "Click the toggle",
    "Click the icon and check then erase all items", "Click the folder and see if you can click again",
  ])("does not replay %s", q => expect(clickAndInspectGoal(q)).toBe(false));
});

describe("limiting one explicit click", () => {
  it.each(["点一下右侧蓝色编辑图标", "请单击右边第二个小方块", "帮我点一下搜索栏旁边的控件", "Click the blue shape"])(
    "limits a named target even outside generic location grammar: %s", text => expect(singleClickBudget(text)).toBe(true));
  it.each(["双击文件夹", "右键点击菜单", "点击两次", "点击下一页，按下回车", "Click the tab and close it", "Click twice"])(
    "preserves the scope of %s", text => expect(singleClickBudget(text)).toBe(false));
});
