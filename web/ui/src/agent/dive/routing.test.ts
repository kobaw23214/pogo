import { describe, expect, it } from "vitest";
import { diveRoute, needsDesktopView, viewConfirmation } from "./routing";

describe("final Dive utterances", () => {
  it.each([
    "请问3加5等于几？", "3加5等于几？", "你现在在做什么？", "还要多久", "现在到哪一步了", "能看到桌面吗",
    "一边操作一边解释一下原理。", "继续操作，我问个问题", "还有一个想法",
    "暂停是什么意思", "停止以后会发生什么", "继续？", "可以继续吗？",
    "改成这样会不会更好", "打开文件一般要多久", "如果我说“继续”，你会怎么做？",
    "别停，跟我聊聊。", "不要继续是什么意思", "你先不用管我",
    "What are you doing?", "How long will that take", "Should I say 'pause'?",
    "Change it to blue?", "Continue?", "Let's discuss the approach.",
  ])("keeps the task running when discussing %s", text => {
    expect(diveRoute(text, true)).toEqual({ kind: "ask", text });
  });

  it.each(["你好", "嗨", "那刚才呢", "为什么", "帮我解释一下", "请介绍一下你的能力", "什么是桌面", "How do I open a window?", "Hello!", "Why?"])(
    "handles idle conversation without starting desktop work: %s", text => {
      expect(diveRoute(text, false)).toEqual({ kind: "ask", text });
    });

  it.each([
    "只观察当前蓝色测试窗口，连续观察15秒后读出数字，不要点击或输入。", "读出测试窗口中显示的数字。",
    "可以看到桌面吗", "测试窗口的数字是多少", "介绍当前测试桌面", "目前开着哪些应用",
    "请问屏幕上有什么？", "能帮我打开浏览器吗？", "Can you see the screen?",
    "What apps are open on my desktop?", "Could you open the document?",
  ])("preserves the initial visual request %s", text => {
    expect(diveRoute(text, false).kind).toBe("start");
    expect(diveRoute(text, false, true).kind).toBe("start");
  });

  it.each(["打开一个新窗口", "查看下一个项目", "请新建一个文档", "帮我点击下一步", "请先输入文字", "Please switch to the next window"])(
    "distinguishes a new explicit command from steering: %s", text => {
      expect(diveRoute(text, true)).toEqual({ kind: "start", text });
      expect(diveRoute(text, false, true).kind).toBe("start");
    });

  it.each(["别说了", "停止播报", "先别说", "不要再说了", "停止说话", "请暂停朗读。", "Stop speaking", "Please stop talking."])(
    "only silences playback for %s", text => {
      expect(diveRoute(text, true)).toEqual({ kind: "quiet" });
      expect(diveRoute(text, false)).toEqual({ kind: "quiet" });
    });

  it.each([
    "改成现在就读出蓝色测试窗口中的数字，不要点击或输入。",
    "改成马上读出蓝色区域的四位数字。",
    "请把当前目标换成第二项",
    "Actually, change the goal to red",
  ])("recognizes an explicit correction without authorizing resume: %s", text => {
    expect(diveRoute(text, true)).toMatchObject({ kind: "edit", resume: false });
  });

  it("routes explicit controls while keeping discussion available after a task ends", () => {
    expect(diveRoute("Please pause the task.", true)).toEqual({ kind: "pause" });
    expect(diveRoute("Cancel the current task!", true)).toEqual({ kind: "stop" });
    expect(diveRoute("Resume the task.", true)).toEqual({ kind: "resume" });
    expect(diveRoute("暂停", true)).toEqual({ kind: "pause" });
    expect(diveRoute("先别动", true)).toEqual({ kind: "pause" });
    expect(diveRoute("取消任务", true)).toEqual({ kind: "stop" });
    expect(diveRoute("退出 Dive 模式", true)).toEqual({ kind: "exit" });
    expect(diveRoute("不要继续", true)).toEqual({ kind: "pause" });
    expect(diveRoute("继续。", true)).toEqual({ kind: "resume" });
    expect(diveRoute("不对，换成其他颜色。", true)).toEqual({ kind: "edit", text: "不对,换成其他颜色", resume: false });
    expect(diveRoute("改为输入蓝天，然后继续。", true)).toEqual({ kind: "edit", text: "改为输入蓝天", resume: true });
    expect(diveRoute("Change to red and continue.", true)).toEqual({ kind: "edit", text: "Change to red", resume: true });
    expect(diveRoute("再详细一点", false, true).kind).toBe("ask");
    expect(diveRoute("再详细一点", true).kind).toBe("ask");
    expect(diveRoute("谢谢", true).kind).toBe("unclear");
    expect(diveRoute("？", true).kind).toBe("unclear");
  });
});

describe("fresh desktop inspection after conversation", () => {
  it.each(["是回收站里源有什么？", "回收站里有什么？", "回收站是空的吗？", "帮我看看下载文件夹里有哪些文件",
    "下载目录下有多少个文件？", "What's in my Downloads folder?", "How many files are in my folder?"])(
    "requests the desktop for %s only while idle", text => {
      expect(diveRoute(text, false).kind).toBe("start");
      expect(diveRoute(text, false, true).kind).toBe("start");
      expect(diveRoute(text, true, true).kind).toBe("ask");
    });
  it.each(["回收站有什么用？", "回收站有什么作用？", "回收站里一般有什么？", "回收站里能恢复文件吗？",
    "什么是回收站？", "文件夹和目录有什么区别？", "请解释“回收站里有什么”", "What is a recycle bin?"])(
    "doesn't inspect for a knowledge question %s", text => {
      expect(diveRoute(text, false, true).kind).toBe("ask");
    });
  it("waits for the object of an incomplete request", () => {
    expect(diveRoute("可以帮我看一下。", false).kind).toBe("target");
    expect(diveRoute("可以帮我看一下。", false, true).kind).toBe("target");
  });
});

describe("current-view references", () => {
  it.each(["看回收站", "哦，看一下回收站里有什么。", "回收站几项？", "看看工作目录", "帮我检查下载文件夹", "Check my downloads"])(
    "does not lose an explicit location after a side answer: %s", text => {
      expect(diveRoute(text, false, true).kind).toBe("start");
    });
  it.each(["不，对你应该全屏看一下。", "不对你应该把回头站全屏看一下。", "里面有几项？", "一共有多少", "有多少个？",
    "那里面有多少个文件", "里面具体有多少个文件或文件夹？", "里面的条目数量是多少？", "放大再看", "全屏看一下", "里面有什么？", "你再数一下", "How many items are there?"])(
    "requires recent desktop context for %s", text => {
      expect(diveRoute(text, false, true, true).kind).toBe("start");
      expect(diveRoute(text, false, true).kind).toBe("ask");
      expect(diveRoute(text, true, true, true).kind).toBe("ask");
    });
  it.each(["你现在在做什么", "你一共操作了多少次？", "怎么把窗口全屏", "如果全屏看一下会怎样？", "回收站有什么用？",
    "请不要看文件夹", "解释“全屏看一下”", "文件夹里的内容一般有什么？", "你觉得有多少个？", "你有多少个模型", "多少？"])(
    "does not borrow the view for %s", text => expect(diveRoute(text, false, true, true).kind).toBe("ask"));
});

describe("shared desktop perception", () => {
  it.each(["现在能看到什么？", "刚才那个窗口里有什么？", "状态栏显示几项", "里面有几项？", "这个报错写什么", "这个报错是什么意思？",
    "屏幕上有什么变化", "有变化吗？", "请帮我读出当前窗口的数字", "放大看看右下角小字", "进度条在动吗", "画面变了没有？",
    "What does the status bar say?", "What changed on screen?", "Can you read this error?", "How many items are there?", "What changed?", "底部数字是多少？"])(
    "inspects the same view during a task and requests a fresh view when idle for %s", text => {
      expect(needsDesktopView(text, true)).toBe(true);
      expect(diveRoute(text, true, true, true).kind).toBe("ask");
      expect(diveRoute(text, false, true, true).kind).toBe("start");
    });
  it.each(["请不要看桌面", "别查看当前窗口", "不用看屏幕，跟我说说计划", "Do not look at my screen"])(
    "keeps a declined screen request out of both visual routes %s", text => {
      expect(needsDesktopView(text, true)).toBe(false);
      expect(diveRoute(text, false, true, true).kind).toBe("ask");
    });
  it.each(["三加五等于几？", "屏幕刷新率有什么用？", "状态栏是什么东西？", "什么是状态栏？", "如何放大窗口？", "打开一个新窗口",
    "刚才你做了什么？", "你在做什么？", "现在任务进度怎么样", "操作了几项？", "还需多久", "你觉得有什么变化？",
    "请不要看桌面", "不用看窗口，我想问个问题", "如果我问屏幕上有什么会怎样？", "别看屏幕，解释这个报错", "你觉得多少个合适？",
    "What is a window?", "How do I read the status bar?", "What are you doing?"])(
    "does not use images for %s", text => expect(needsDesktopView(text, true)).toBe(false));
});

describe("confirming the result of a desktop action", () => {
  it.each(["帮我看一下打开的文件夹有哪些。", "请帮我看看打开了哪几个文件夹", "看看开着的窗口有哪些？", "请查看一下打开的应用有哪些"])(
    "treats a question about currently open items as a read-only check: %s", q => {
      expect(viewConfirmation(q, false)).toBe(true);
      expect(diveRoute(q, false, true, true).kind).toBe("start");
      expect(diveRoute(q, true, true, true).kind).toBe("ask");
    });
  it.each(["就是左下角的那个文件夹，它被折叠起来了，你帮我看一下，它点一下，然后看一下打开了哪几个文件夹。", "请点击图标看看打开了哪几个窗口", "点击菜单看看有哪些"])(
    "keeps the explicit click in compound requests: %s", q => {
      expect(viewConfirmation(q, true)).toBe(false);
      expect(diveRoute(q, false, true, true).kind).toBe("start");
    });
  it.each(["不是不是，是左下角的搜索框的右右边的一个文件夹。", "右边那个", "上面第二个"])(
    "does not turn an unbound location into a new command: %s", q => {
      expect(diveRoute(q, false).kind).toBe("ask");
      expect(diveRoute(q, true).kind).toBe("ask");
    });
  it.each([
    "现在是不是打开了很多文件夹？", "呃，现在是不是打开了很多文件夹。", "现在是不是打开了很多文件夹",
    "现在开着几个文件夹", "打开了多少个窗口？", "是不是开了好几个程序", "现在有没有打开的文件夹？",
    "桌面上是不是有很多文件夹开着", "现在有几个窗口开着？", "现在开着哪些应用？", "是不是有很多标签页打开了？",
    "现在文件夹是不是都打开了", "这几个窗口还开着吗？", "現在是不是打開了很多資料夾？", "How many folders are open?",
    "打开的文件夹是不是很多", "开着的窗口有几个", "有多少个文件夹是打开的？",
  ])("requires visual evidence, never another open command: %s", q => {
    expect(viewConfirmation(q, false)).toBe(true);
    expect(needsDesktopView(q, true)).toBe(true);
    expect(diveRoute(q, true, true, true)).toEqual({ kind: "ask", text: q });
    expect(diveRoute(q, false, true, true).kind).toBe("start");
  });
  it.each([
    "是不是打开了很多文件夹会卡？", "昨天是不是打开了很多文件夹？", "是不是打开了灯？", "是不是应该打开很多文件夹？",
    "是不是要打开所有文件夹？", "请不要看屏幕，现在是不是打开了很多文件夹？", "解释一下“是不是打开了很多文件夹”",
    "如果打开了很多文件夹会怎样？", "现在是不是打开了很多文件夹，然后把它们关上？",
  ])("doesn't inspect for a hypothetical, historical or unrelated question: %s", q => {
    expect(viewConfirmation(q)).toBe(false);
    expect(needsDesktopView(q, true)).toBe(false);
    expect(diveRoute(q, false, true, true).kind).toBe("ask");
  });
  it.each([
    "啊，你关完了吗？", "都关掉了吗？", "那，两个都关了没", "你刚才全都关掉了没有？", "都关完了吧。",
    "嗯，你是不是已经关完了？", "你把它们都关了吗", "关了没？", "你关完了？", "你已经都关好了，是吧？",
    "啊，您都關完了嗎？", "哦，关完了没有啊", "你刚刚有没有关掉它们？",
  ])("requires desktop context to verify a spoken result without replaying the command: %s", q => {
    expect(viewConfirmation(q, true)).toBe(true);
    expect(needsDesktopView(q, true)).toBe(true);
    expect(diveRoute(q, true, true, true)).toEqual({ kind: "ask", text: q });
    expect(diveRoute(q, false, true, true).kind).toBe("start");
    expect(viewConfirmation(q, false)).toBe(false);
    expect(needsDesktopView(q, false)).toBe(false);
    expect(diveRoute(q, false, true, false)).toEqual({ kind: "ask", text: q });
  });
  it.each(["啊，两个窗口都关完了吗？", "你把那两个页面都关了没？", "现在应用都关好了吗？", "刚才那个文件管理器关闭了吗？", "这个浏览器关了没？"])(
    "recognizes a named desktop target even without an earlier turn: %s", q => {
      expect(viewConfirmation(q, false)).toBe(true);
      expect(diveRoute(q, false).kind).toBe("start");
    });
  it.each([
    "啊，你忙完了吗？", "做完了吗？", "你关心我吗？", "你把灯都关掉了吗？", "门都关好了吗？",
    "你觉得都关掉了吗？", "假如都关掉了会怎样？", "解释一下“你关完了吗”", "你说的都关掉了吗是什么意思？",
    "先别看屏幕，你关完了吗？", "请不要读屏，都关掉了吗？", "不是让你都关掉了吗？", "你能把它们都关掉吗？",
    "你觉得这两个窗口都关掉了吗？", "不是让你把窗口关了吗？", "先别关闭窗口", "请不要把这两个窗口关掉",
  ])("does not infer screen access from a related conversation: %s", q => {
    expect(viewConfirmation(q, true)).toBe(false);
    expect(needsDesktopView(q, true)).toBe(false);
    expect(diveRoute(q, false, true, true).kind).toBe("ask");
  });
  it.each(["分别关闭两个窗口", "把窗口都关掉吧", "关闭窗口"])("still dispatches the direct command: %s", q => {
    expect(viewConfirmation(q, true)).toBe(false);
    expect(diveRoute(q, false, true, true)).toEqual({ kind: "start", text: q });
  });
  it.each(["把它们都关掉吧", "你先别关", "别关掉", "都关了", "关完了继续操作", "都关掉了吗，然后帮我打开另一个"])(
    "does not recast commands, negations or multiple clauses as confirmation: %s", q => {
      expect(viewConfirmation(q, true)).toBe(false);
    });
  it("distinguishes a named desktop target from an ambiguous reference without prior context", () => {
    expect(diveRoute("你打开了一个文件管理器是吗？", false, true, false).kind).toBe("start");
    expect(diveRoute("你打开了什么？", false, true, false).kind).toBe("ask");
    expect(needsDesktopView("你打开了什么？", false)).toBe(false);
    expect(needsDesktopView("你打开了一个文件管理器是吗？", false)).toBe(true);
  });
  it.each(["你打开了一个文件管理器是吗？", "你刚才是不是打开了一个窗口", "你打开了什么？", "刚才你打开的是哪个窗口？", "已经打开了吗", "那个页面关闭了吗？", "Did you open the file manager?", "Is that window open?"])("asks for visual evidence of %s", q => {
    expect(viewConfirmation(q)).toBe(true);
    expect(needsDesktopView(q, true)).toBe(true);
    expect(diveRoute(q, false, true, true).kind).toBe("start");
    expect(diveRoute(q, true, true, true).kind).toBe("ask");
  });
  it.each(["能帮我打开浏览器吗？", "帮我打开一个文件管理器", "你能打开它吗？", "怎么打开文件管理器？", "你刚才在做什么？",
    "不要看屏幕，你打开了它吗？", "如果你打开了它，会怎么样？", "打开这份文件，然后看看当前页面。", "输入“你打开了一个文件管理器是吗？”",
    "Can you open the folder?", "Why did you open the folder?", "Did you open it and then click next?"])("does not turn %s into a fresh confirmation", q => {
    expect(viewConfirmation(q)).toBe(false);
  });
  it.each(["看一下，C 盘有什么？", "看一下。C盘有什么？", "你帮我看一下C 盘有什么？", "看一下 F: 有什么？", "Q盤裡有什麼？", "What's in drive Z?"])("recognizes both clauses in %s", q => {
    expect(diveRoute(q, false, true).kind).toBe("start");
  });
});

describe("open item inventory", () => {
  it.each([
    "帮我看一下打开的文件夹有哪些。", "当前打开的窗口和标签页有哪些", "现在打开了多少文件夹",
    "列出已打开的所有窗口和标签页", "有几个窗口开着", "现在开着哪些标签页", "现在打开了哪几个文件夹？",
    "请列出当前桌面所有打开的文件夹，包括最小化的", "帮我看看现在打开的窗口都有哪些？",
    "帮我看一下现在已经打开了哪些文件夹？", "查看当前已打开的所有文件夹名", "当前全部已开的文件夹有哪些",
    "有哪些窗口和标签页是开着的？", "請列出已打開的視窗和分頁", "当前打开的文件夹、窗口和标签页数量是多少",
    "Which folders are currently open?", "How many windows and tabs are open?", "Please list all open windows and tabs.",
    "What folders do I have open?", "Could you list open tabs and windows on my desktop?",
    "Could you give me a list of all open folders and tabs?", "Can you provide a list of all open windows?",
    "List the titles of all open windows, including minimized windows.", "Show me the open folders.",
  ])("inspects only the current open items for %s", q => {
    expect(viewConfirmation(q, false)).toBe(true);
    expect(needsDesktopView(q, false)).toBe(true);
    expect(diveRoute(q, true, true, true)).toEqual({kind:"ask", text:q});
    expect(diveRoute(q, false, true, false).kind).toBe("start");
  });

  it.each([
    "打开几个文件夹", "打开所有窗口和标签页", "关闭所有打开的文件夹", "把打开的窗口都最小化", "点击图标，然后看看打开了哪些文件夹",
    "就是左下角的那个文件夹，它被折叠起来了，你帮我点一下，然后看一下打开了哪几个文件夹。",
    "如果打开的标签页太多会卡吗？", "昨天打开了几个窗口", "你能解释一下打开的文件夹有多少吗", "请不要看桌面上的打开窗口",
    "What is an open window?", "What is a folder?", "Open a folder", "Click the menu and list all open tabs", "How many tabs were open yesterday?", "Do not list open windows",
    "If I open more folders, will it be slow?", "Please explain how many tabs I can open", "How do I list open tabs?",
  ])("does not turn actions or unrelated text into inventory requests: %s", q => {
    expect(viewConfirmation(q)).toBe(false);
  });
});

describe("opening a target in continuous conversation", () => {
  it.each(["帮我打开一下。", "嗯，帮我打开。", "呃，你能帮我打开一下吗？", "请打开那个", "请帮我打开一下那个。", "Please open it.", "在应用里打开一下", "你帮我打开一下"])(
    "asks what to open locally for %s", raw => {
      expect(diveRoute(raw, false, true, true).kind).toBe("openTarget");
      expect(diveRoute(raw, false).kind).toBe("openTarget");
    });
  it.each(["那个grome浏览器，然后打开B站。", "在Cme me打开B站。", "在浏览器里打开一个网站", "用图像查看器打开示例图片。", "请在应用 A 中打开帮助页", "在当前窗口中打开设置", "In Example Reader, open the introduction."])(
    "routes the positive action even during an ongoing conversation: %s", raw => {
      expect(diveRoute(raw, false, true, true)).toEqual({kind:"start", text:raw});
      expect(diveRoute(raw, true, true, true).kind).toBe("start");
      expect(viewConfirmation(raw, true)).toBe(false);
    });
  it.each(["呃，你打开了吗？我没看到。", "打开了吗，我这边没看见", "嗯，你打开了没有？屏幕上没看到。", "你打开了吗我没看到", "Did you open it? I can't see it."])(
    "uses fresh read-only evidence for %s", raw => {
      expect(viewConfirmation(raw, true)).toBe(true);
      expect(needsDesktopView(raw, true)).toBe(true);
      expect(diveRoute(raw,false,true,true).kind).toBe("start");
      expect(diveRoute(raw,true,true,true).kind).toBe("ask");
      expect(diveRoute(raw,false,true,false).kind).toBe("ask");
    });
  it.each(["在编辑器里打开文件有什么风险", "在浏览器里别给我打开这个页面", "在浏览器打开网页是什么意思", "在演示应用里打开帮助页会怎么样？", "如果在应用里打开链接", "不要在浏览器里打开站点", "别用应用打开文件", "解释一下在应用里打开链接", "浏览器，然后打开页面，这句话怎么翻译？", "我说的是‘打开一下’", "在会议上说打开资料", "你打开了吗？再打开一次", "你打开了吗？我没看到，别看屏幕"])(
    "never turns quoted, mixed or declined speech into permission: %s", raw => {
      expect(viewConfirmation(raw,true)).toBe(false);
      expect(diveRoute(raw, false, true, true).kind).toBe("ask");
    });
});
