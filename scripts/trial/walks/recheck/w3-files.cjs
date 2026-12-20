// Walkthrough 16–20, 22, 41–43 (files, undo, background commands, web fetch), as alice.
const { P, open, sleep, focusInfo, tabTo, finish, walk } = require("./kit.cjs");
const state = require("./kit.cjs").state();
const { visible, L } = P;
const only = process.argv[2] ? process.argv[2].split(",") : null;
const want = (k) => !only || only.includes(k);

async function chat(prefix, opts = {}) {
  const t = await open(prefix, { url: state.chat, ...opts });
  const tab = L.sessionsTab(t.page);
  if (await visible(tab)) { await (await P.topmost(tab, 1500)).click({ timeout: 3000 }).catch(() => {}); await sleep(700); }
  await t.page.mouse.move(1420, 450);
  return t;
}
const t0 = (id) => `${require("./kit.cjs").inst("alice").app}/manage/agents/${id}/chat`;

async function preview(page) {
  // The right column's open file: its path line and body text.
  return page.evaluate(() => {
    const panes = [...document.querySelectorAll("aside, [role=complementary], section, div")].filter((el) => {
      const r = el.getBoundingClientRect(); return r.left > innerWidth * 0.55 && r.width > 250 && r.height > 300;
    });
    const p = panes.sort((a, b) => b.getBoundingClientRect().height - a.getBoundingClientRect().height)[0];
    return p ? p.innerText.replace(/\s+\n/g, "\n").slice(0, 900) : "";
  });
}

async function files(t) {
  const { page, inst } = t;
  t.step("清单 18、20：点“修改”的那一行，默认是差异；路径里是 Agent 的名字");
  await P.freshSession(t);
  const sid = await P.send(t, "写几个文件");
  await P.idle(t, 40000);
  await sleep(1000);
  const row = L.main(page).getByRole("button", { name: /report\.md/ }).last();
  const rowAlt = L.main(page).getByText("report.md", { exact: true }).last();
  await t.click((await visible(row)) ? row : rowAlt);
  await sleep(1500);
  const pv = await preview(page);
  t.check(/^[-+]|差异|改动|\+\d|−|删除|新增/m.test(pv) || /运行：`?make test/.test(pv), `打开的是差异（右侧前几行：${pv.split("\n").slice(0, 6).join(" ｜ ")}）`);
  t.check(!/ag_[0-9a-f]{8,}/.test(pv), `右侧路径里没有 Agent 的编号${/ag_[0-9a-f]{8,}/.test(pv) ? "：" + (pv.match(/[^\n]*ag_[0-9a-f]{8,}[^\n]*/) || [""])[0] : ""}`);
  t.note(`右侧路径行：${(pv.match(/[^\n]*report\.md[^\n]*/) || [""])[0]}`);
  await t.shot("01-modified-file-opens", true);
  // A toggle to the whole file, by keyboard.
  const whole = page.getByRole("radio", { name: /整份|全文|文件/ }).or(page.getByRole("tab", { name: /整份|全文|预览/ })).or(page.getByRole("button", { name: /整份|全文/ })).first();
  t.note(`切到整份的控件：${(await visible(whole)) ? await whole.innerText().catch(() => "?") : "没看到"}`);

  t.step("清单 17、19：撤销后已打开的预览刷新；刷新页面后还是“已撤销”，能恢复一次");
  const undo = L.main(page).getByRole("button", { name: "撤销这一轮的改动" }).last();
  t.must(await visible(undo), "卡片下面有“撤销这一轮的改动”");
  await t.click(undo);
  await sleep(700);
  const dialog = page.getByRole("dialog").last();
  const dtext = (await dialog.innerText().catch(() => "")).replace(/\s+/g, " ");
  t.note(`撤销前问的：${dtext.slice(0, 200)}`);
  await t.shot("02-undo-ask", dialog);
  const ok = dialog.getByRole("button", { name: /撤销|确定|还原/ }).last();
  if (await visible(ok)) await t.click(ok);
  await sleep(2000);
  const pv2 = await preview(page);
  t.check(!/运行：`?make test/.test(pv2) && !/刚刚修改/.test(pv2), `撤销后右侧不再是撤销前的内容（${pv2.split("\n").slice(0, 5).join(" ｜ ")}）`);
  const diffAfter = await preview(page);
  const plusLines = (diffAfter.match(/^\s*\d+\s*\+/gm) || []).length;
  t.note(`撤销后“改动”视图：${/运行：/.test(diffAfter) ? "还在显示这一轮的差异" : "不再显示差异"}，页脚 ${(diffAfter.match(/\d+ B[^\n]*/) || [""])[0]}`);
  const wholeTab = page.getByText("整份", { exact: true }).last();
  if (await visible(wholeTab)) {
    await t.click(wholeTab); await sleep(1200);
    const whole = await preview(page);
    const n = (whole.match(/运行：`?make test/g) || []).length;
    t.check(n <= 1, `撤销后切到“整份”是撤销后的内容（“运行：make test”出现 ${n} 次；撤销前是 2 次）`);
    await t.shot("03b-undone-whole", true);
    const diffTab = page.getByText("改动", { exact: true }).last();
    if (await visible(diffTab)) { await diffTab.click().catch(() => {}); await sleep(600); }
  }
  const col = (await P.mainText(page)).replace(/\s+/g, " ");
  t.check(/已撤销/.test(col), "卡片写“已撤销”");
  const restore = L.main(page).getByRole("button", { name: /恢复/ }).last();
  t.check(await visible(restore), "有“恢复”");
  await t.shot("03-undone", true);
  await page.reload({ waitUntil: "load" });
  await sleep(2500);
  const col2 = (await P.mainText(page)).replace(/\s+/g, " ");
  t.check(/已撤销/.test(col2) && !(await visible(L.main(page).getByRole("button", { name: "撤销这一轮的改动" }).last())), "刷新后还是“已撤销”，没变回“撤销这一轮的改动”");
  const restore2 = L.main(page).getByRole("button", { name: /恢复/ }).last();
  t.check(await visible(restore2), "刷新后“恢复”还在");
  await t.shot("04-undone-after-reload");
  if (await visible(restore2)) {
    // Keyboard: Tab from the composer backwards to 恢复.
    await (await P.composer(page)).focus();
    const back = await tabTo(t, (i) => /恢复/.test(i.name), 30, "Shift+Tab");
    t.check(back.n !== null, `从输入框 Shift+Tab ${back.n ?? "＞30"} 次到“恢复”`);
    if (back.n !== null) t.check(back.info.ring, "“恢复”有焦点环");
    await t.click(restore2);
    await sleep(700);
    const d2 = page.getByRole("dialog").last();
    if (await visible(d2)) { await t.shot("05-restore-ask", d2); const ok2 = d2.getByRole("button", { name: /恢复|确定/ }).last(); if (await visible(ok2)) await t.click(ok2); }
    await sleep(1800);
    const col3 = (await P.mainText(page)).replace(/\s+/g, " ");
    t.check(!/已撤销/.test(col3) || /已恢复/.test(col3), `恢复后卡片：${(col3.match(/(已恢复[^。]{0,20}|已撤销[^。]{0,20}|撤销这一轮的改动)/g) || []).join(" ｜ ")}`);
    await t.shot("06-restored");
  }
  t.metric("sid", sid);
}

async function rail(t) {
  const { page } = t;
  t.step("清单 22：右栏按钮的名字");
  const names = await page.evaluate(() => {
    const xs = [...document.querySelectorAll("button")].filter((b) => { const r = b.getBoundingClientRect(); return r.left > innerWidth - 60 && r.width > 0; });
    return xs.map((b) => b.getAttribute("aria-label") || b.getAttribute("title") || b.innerText.trim());
  });
  t.check(names.some((n) => /浏览器与终端/.test(n)) && !names.some((n) => /^面板$/.test(n)), `右栏：${names.join(" / ")}`);
  await t.shot("07-rail");
}

async function background(t) {
  const { page } = t;
  t.step("清单 41、42：后台命令跑完只画一行；任务面板列出它");
  await P.freshSession(t);
  await P.send(t, "后台命令");
  // A command needs a yes at "只问命令".
  for (let i = 0; i < 3; i += 1) {
    if (await visible(L.gateAllow(page))) { await sleep(800); await t.click(L.gateAllow(page)); }
    await sleep(1200);
  }
  await sleep(2000);
  const tasks = page.getByTestId("background-tasks-open");
  const toolbar = (await L.main(page).innerText()).match(/\d+ 个后台任务[^\n]*/);
  t.note(`输入框工具行：${toolbar ? toolbar[0] : "没看到“N 个后台任务”"}`);
  await t.shot("08-bg-running", true);
  // Wait for the end (the mock's command is short) and the line it leaves.
  const done = await t.until("后台命令跑完的那一行", async () => /后台命令(跑完|结束|已结束)|退出码/.test(await P.mainText(page)), 70000, 1000).catch(() => false);
  const text = (await P.mainText(page)).replace(/\s+/g, " ");
  t.check(!!done, `跑完后对话里有一行：${(text.match(/[^。]{0,30}(后台命令(跑完|结束|已结束)|退出码)[^。]{0,40}/) || [""])[0]}`);
  t.check(!/task-notification|SYSTEM NOTIFICATION|NOT USER INPUT/.test(text), "没有露出内部通知的原文");
  await t.shot("09-bg-ended", true);
  const view = L.main(page).getByRole("button", { name: /查看/ }).last();
  if (await visible(view)) {
    await t.click(view);
    await sleep(1500);
    const right = await preview(page);
    t.check(/后台|命令|sleep|echo/.test(right), `“查看”打开任务面板里的这条命令：${right.split("\n").slice(0, 5).join(" ｜ ")}`);
    await t.shot("10-bg-in-tasks", true);
  } else if (await visible(tasks)) {
    await t.click(tasks); await sleep(1200);
    const right = await preview(page);
    t.check(/后台命令|sleep|echo/.test(right) && !/还没有后台任务/.test(right), `任务面板：${right.split("\n").slice(0, 6).join(" ｜ ")}`);
    await t.shot("10-bg-in-tasks", true);
  }
}

async function webFetch(t) {
  const { page } = t;
  t.step("清单 43：读取网页失败的原因用读的人的话");
  await P.freshSession(t);
  await P.send(t, "搜一下 pogo 的发布说明");
  for (let i = 0; i < 4; i += 1) { if (await visible(L.gateAllow(page))) { await sleep(800); await t.click(L.gateAllow(page)); } await sleep(1500); }
  await P.idle(t, 40000).catch(() => {});
  await sleep(800);
  // Open the run's steps.
  const line = L.processLine(page);
  if (await visible(line)) { await line.click(); await sleep(900); }
  const text = (await P.mainText(page)).replace(/\s+/g, " ");
  const fetchRow = (text.match(/读取网页[^｜]{0,160}/) || [""])[0];
  t.check(!!fetchRow, `有“读取网页”那一行：${fetchRow}`);
  t.check(!/web_fetch|not a public address|fetching https?:/.test(text), `失败原因不是服务端英文原话${/web_fetch|fetching/.test(text) ? "：" + (text.match(/[^。]{0,40}(web_fetch|fetching)[^。]{0,60}/) || [""])[0] : ""}`);
  await t.shot("11-fetch-failed", true);
  // The row's details.
  const row = L.main(page).getByRole("button", { name: /读取网页/ }).last();
  if (await visible(row)) { await t.click(row); await sleep(800); await t.shot("12-fetch-failed-open", true); const tx = (await P.mainText(page)).replace(/\s+/g, " "); t.note(`点开后：${(tx.match(/读取网页[^]{0,240}/) || [""])[0]}`); }
}

(async () => {
  if (want("files")) await walk(files, await chat("w17-files"));
  if (want("rail")) await walk(rail, await chat("w22-rail"));
  if (want("bg")) await walk(background, await chat("w41-bg"));
  if (want("fetch")) await walk(webFetch, await chat("w43-fetch", { url: t0(state.web) }));
  await finish("w3.json");
})();
