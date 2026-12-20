// Features merged in the fourth wave: allow rules, plan mode and the plan card,
// slash commands, the command palette and the shortcut table, where focus goes
// when a dialog closes, the file panel, stopping a task's run, attachments and
// the dark skin.
const fs = require("fs");
const path = require("path");
const {
  sleep, L, composer, focusInComposer, visible, mainText, columnText, openChat, freshSession, send, idle,
  watchGates, waitGate, api, contrast, runState, gateMoreRows, tempAgent, eventsApart, pullEventsApart,
} = require("./page.cjs");

const cases = [];
const test = (name, title, run, opts = {}) => cases.push({ name, title, run, ...opts });

/** Deletes every rule — allow, ask, deny, card-saved or in a group of one's own — this instance's operator saved for an Agent (the sample one by default). */
async function clearRules(inst, agentId = inst.agentId) {
  const listed = await api(inst, "GET", `/api/apps/${agentId}/assistant/approval-rules`).catch(() => ({ rules: [] }));
  for (const rule of [...(listed.rules || []), ...(listed.ask || []), ...(listed.deny || [])]) await api(inst, "DELETE", `/api/apps/${agentId}/assistant/approval-rules/${rule.id}`).catch(() => {});
  for (const group of listed.groups || []) if (group.kind !== "preset") await api(inst, "DELETE", `/api/apps/${agentId}/assistant/approval-rules/groups/${group.id}`).catch(() => {});
}

/** An Agent of the case's own, with the sample Agent's tools, at the default level ("只问命令"): rules are per Agent. */
async function ruleAgent(t, name) {
  const listed = await api(t.inst, "GET", "/api/manage/agents");
  const sample = (Array.isArray(listed) ? listed : listed.agents || listed.items || []).find((a) => a.id === t.inst.agentId) || {};
  return tempAgent(t, { name, ...(sample.tools ? { tools: sample.tools } : {}) });
}

/** Opens every folded run of the conversation, so that its steps' rows are on the page. */
async function expandRuns(page) {
  for (let i = 0; i < 8; i += 1) {
    const folded = L.main(page).locator('button[aria-expanded="false"][aria-controls]').filter({ hasText: /已工作|已完成 \d+ 步/ });
    if (!(await folded.count())) return;
    await folded.first().click().catch(() => {});
    await sleep(300);
  }
}

test("allow-rules", "确认卡上的“以后都允许”：存成规则，列表里看得到，同一条命令以后不再问", async (t) => {
  const { page, inst } = t;
  // A saved rule would stop the confirmation cases' card from showing: always clear them.
  await clearRules(inst);
  t.after(() => clearRules(inst));
  await openChat(t);
  await freshSession(t);
  await send(t, "演示只读命令");
  await waitGate(t);
  // Two answers on the card, and the rest under "更多" (ux-decisions-20261114 #1, #2).
  const answers = (await L.gate(page).locator("button[data-gate-answer]").allInnerTexts()).map((s) => s.replace(/\s+/g, " ").trim());
  t.check(answers.length === 2 && /^拒绝/.test(answers[0]) && /^允许/.test(answers[1]), `确认卡上只有“拒绝”“允许”两个回答（${answers.join(" / ")}）`);
  const more = L.gateMore(page).first();
  t.must(await visible(more), "确认卡上有“更多”");
  await more.click();
  // One row per rule on offer, its scope under it; this command has one way to be saved.
  const always = page.getByRole("menuitem", { name: /以后都允许/ }).first();
  await t.until("“更多”里有“以后都允许”", () => visible(always), 3000).catch(() => {});
  t.must(await visible(always), "“更多”里有“以后都允许”");
  await always.click();
  const notice = page.getByRole("status").filter({ hasText: /已存进「以后都允许」/ });
  await t.until("提示规则已保存", () => visible(notice), 8000)
    .then(() => t.check(true, "提示“已存进「以后都允许」：…”"), () => t.check(false, "提示“已存进「以后都允许」：…”"));
  t.step("看规则列表");
  const view = notice.getByRole("button", { name: "查看" });
  if (await visible(view)) {
    await view.click();
    // Board 67: 查看 opens the group the rule went into, the rule lit.
    const group = page.getByRole("dialog", { name: "以后都允许" });
    await t.until("“以后都允许”这一组打开", () => visible(group), 5000).catch(() => {});
    const row = group.locator('[data-testid="rule-row"]').filter({ hasText: /mkdir -p build/ });
    await t.until("组里读出来", () => visible(row), 8000)
      .then(() => t.check(true, "直接打开“以后都允许”这一组，里面有刚存的这条命令"), () => t.check(false, "直接打开“以后都允许”这一组，里面有刚存的这条命令"));
    t.check(/整条命令/.test(await row.innerText().catch(() => "")), "“这条命令”存成整条命令，标“整条命令”");
    // Esc steps back to the list first, then closes it.
    await page.keyboard.press("Escape");
    const list = page.getByRole("dialog", { name: "命令规则" });
    await t.until("Esc 先回到规则组列表", () => visible(list), 5000)
      .then(() => t.check(true, "Esc 先回到规则组列表"), () => t.check(false, "Esc 先回到规则组列表"));
    await page.keyboard.press("Escape");
    await t.until("规则列表关掉", async () => !(await visible(list)), 5000).catch(() => {});
  } else t.check(false, "提示上有“查看”，能打开规则列表");
  await idle(t);
  t.check(/看完了/.test(await mainText(page)) && !/已拒绝/.test(await mainText(page)), "存规则的同时这一次也允许了，跑完");
  const rules = (await api(inst, "GET", `/api/apps/${inst.agentId}/assistant/approval-rules`)).rules || [];
  t.check(rules.some((r) => /mkdir -p build/.test(r.command || "")), `接口里有这条规则（${rules.length} 条）`);

  t.step("同一条命令再来一次");
  await freshSession(t);
  await watchGates(page);
  await send(t, "演示只读命令");
  await idle(t);
  const gates = await page.evaluate(() => window.__e2eGates || []);
  t.check(!gates.some((g) => /mkdir -p build/.test(g.text)), "同一条命令这次没有出确认卡");
  t.check(/看完了/.test(await mainText(page)), "直接跑完");
}, { serial: true });

test("ask-rule", "“总是先问”：本来不问的命令也先问，卡上写明是哪条规则（读屏一起读），不给“不再问”“以后都允许”，运行摘要里带着规则", async (t) => {
  const { page, inst } = t;
  const agent = await ruleAgent(t, "走查先问规则");
  await api(inst, "POST", `/api/apps/${agent.id}/assistant/approval-rules`, { kind: "prefix", prefix: ["uname"], effect: "ask" });
  const sid = await agent.session();
  await openChat(t, agent.chat(sid));
  // "pwd && ls -la && uname -sm" only reads: without the rule it runs with no card.
  await send(t, "演示只读命令");
  await waitGate(t);
  const card = L.gate(page);
  const text = (await card.innerText()).replace(/\s+/g, " ");
  t.check(/uname -sm/.test(text), `卡上是那条只读命令（${text.slice(0, 80)}）`);
  t.check(/这一步要先问你：「总是先问」里的 所有 uname … 命令/.test(text), `卡上写明是哪个组的哪条规则（${text.slice(0, 120)}）`);
  const described = await card.locator("[data-gate-id]").first().evaluate((el) => {
    const ids = (el.getAttribute("aria-describedby") || "").split(/\s+/).filter(Boolean);
    return ids.map((id) => (document.getElementById(id) || {}).textContent || "").join(" ");
  }).catch(() => "");
  t.check(/总是先问/.test(described), `读屏把这条规则当作卡片的说明读出（“${described}”）`);
  const rows = await gateMoreRows(page);
  t.check(!rows.some((row) => /不再问|以后都允许/.test(row)), `不给“本会话不再问”“以后都允许”：先问的规则照样会问（更多里：${rows.join(" / ") || "没有"}）`);
  t.check(rows.some((row) => /^总是拒绝/.test(row)), `“更多”里有“总是拒绝”（${rows.join(" / ") || "没有"}）`);
  // The run summary a hidden page reads (GET /api/sessions/runs) names the rule too.
  const runs = await api(inst, "GET", `/api/sessions/runs?ids=${encodeURIComponent(sid)}`);
  const gates = ((runs.runs || {})[sid] || {}).gates || [];
  t.check(gates.some((g) => g.ask_rule === "uname" && g.ask_group === "saved-ask"), `运行摘要里的这张卡带着规则和它的组（${JSON.stringify(gates)}）`);
  await L.gateAllow(page).first().click();
  // The next command writes: it asks as it always did.
  await t.until("下一张卡", async () => /mkdir -p build/.test(await L.gate(page).innerText().catch(() => "")), 25000);
  const next = (await L.gate(page).innerText()).replace(/\s+/g, " ");
  t.check(!/总是先问/.test(next), "不是规则问的卡，不提规则");
  await L.gateAllow(page).first().click();
  await idle(t);
  t.check(/看完了/.test(await mainText(page)), "允许之后照常跑完");
}, { timeout: 120000 });

test("deny-rule", "“总是拒绝”：卡上存下拒绝规则，下一次同样的命令不出卡就被拦下，过程里写明是哪条规则拦的，点开规则列表能删", async (t) => {
  const { page, inst } = t;
  const agent = await ruleAgent(t, "走查拒绝规则");
  const sid = await agent.session();
  await openChat(t, agent.chat(sid));
  await send(t, "演示只读命令");
  await t.until("写文件那一步的卡", async () => /mkdir -p build/.test(await L.gate(page).innerText().catch(() => "")), 25000);
  const rows = await gateMoreRows(page);
  t.check(rows.some((row) => /^总是拒绝\s*这条命令$/.test(row)) && rows.some((row) => /^总是拒绝\s*所有 mkdir … 命令$/.test(row)), `“更多”里“总是拒绝”有这条命令和所有 mkdir 命令两行（${rows.join(" / ")}）`);
  t.check(rows.findIndex((row) => /^以后都允许/.test(row)) < rows.findIndex((row) => /^总是拒绝/.test(row)), "“总是拒绝”排在“以后都允许”后面");
  await L.gateMore(page).first().click();
  await page.getByRole("menuitem", { name: /总是拒绝/ }).filter({ hasText: /所有 mkdir … 命令/ }).first().click();
  const notice = page.getByRole("status").filter({ hasText: /已存进「总是拒绝」：mkdir/ });
  await t.until("提示拒绝规则已保存", () => visible(notice), 8000)
    .then(() => t.check(true, "提示“已存进「总是拒绝」：mkdir”"), () => t.check(false, "提示“已存进「总是拒绝」：mkdir”"));
  await idle(t);
  t.check(/已拒绝/.test(await mainText(page)), "这一次就拒绝了（过程里记下“已拒绝”）");
  const saved = await api(inst, "GET", `/api/apps/${agent.id}/assistant/approval-rules`);
  t.check((saved.deny || []).some((r) => (r.prefix || []).join(" ") === "mkdir") && !(saved.rules || []).length,
    `存成拒绝规则，没有存成允许规则（拒绝 ${(saved.deny || []).length} 条，允许 ${(saved.rules || []).length} 条）`);

  t.step("同一条命令，另一场对话");
  const second = await agent.session();
  await openChat(t, agent.chat(second));
  await watchGates(page);
  await send(t, "演示只读命令");
  await idle(t);
  const gates = await page.evaluate(() => window.__e2eGates || []);
  t.check(!gates.some((g) => /mkdir/.test(g.text)), `这次没有出确认卡（${gates.map((g) => g.text).join(" / ") || "没有卡"}）`);
  await expandRuns(page);
  const line = L.main(page).getByTestId("step-rule-refused").first();
  await t.until("那一步下面写明规则", () => visible(line), 10000).catch(() => {});
  const said = (await line.innerText().catch(() => "")).replace(/\s+/g, " ").trim();
  t.check(/没有运行，因为你存了“总是拒绝”：所有 mkdir … 命令/.test(said), `过程里那一步写明是哪条规则拦的（${said || "没有"}）`);
  const headers = (await L.main(page).locator(".tool-call-header").allInnerTexts()).map((row) => row.replace(/\s+/g, " ").trim()).join(" / ");
  t.check(/按规则拒绝/.test(headers) && !/失败/.test(headers), `那一步写“按规则拒绝”，不算失败（${headers.slice(0, 160)}）`);
  t.check(/看完了/.test(await mainText(page)), "模型知道没有运行，照常收尾");
  // Forced colours take a text button's colour away: underlined, it still reads as something to press.
  await page.emulateMedia({ forcedColors: "active" });
  const underlined = await line.getByRole("button", { name: "查看规则" }).evaluate((el) => getComputedStyle(el).textDecorationLine).catch(() => "");
  await page.emulateMedia({ forcedColors: "none" });
  t.check(/underline/.test(underlined), `强制高对比下“查看规则”带下划线（${underlined || "没量到"}）`);

  t.step("从那一行打开规则列表：这一步的命令已经试上，删掉这条规则");
  await line.getByRole("button", { name: "查看规则" }).click();
  const dialog = page.getByRole("dialog", { name: "命令规则" });
  await t.until("规则列表打开", () => visible(dialog), 5000);
  const verdict = dialog.getByTestId("rule-verdict");
  await t.until("试一条命令的结果", () => visible(verdict), 8000).catch(() => {});
  const told = (await verdict.innerText().catch(() => "")).replace(/\s+/g, " ").trim();
  t.check(/不会运行：「总是拒绝」里的 \^mkdir\( \|\$\) 对上了/.test(told), `打开时这一步的命令已经试上，说是哪个组哪条规则拦的（${told || "没有"}）`);
  const row = dialog.locator('[data-testid="rule-group"][data-group-id="saved-deny"]');
  t.check(/总是拒绝[\s\S]*对上/.test(await row.innerText().catch(() => "")), "“总是拒绝”这一组标出对上了");
  await row.getByTestId("rule-group-open").click();
  const group = page.getByRole("dialog", { name: "总是拒绝" });
  const remove = group.getByRole("button", { name: "删除规则 ^mkdir( |$)" });
  await t.until("“总是拒绝”这一组打开", () => visible(remove), 5000)
    .then(() => t.check(true, "删除按钮的名字带着是哪条规则"), () => t.check(false, "删除按钮的名字带着是哪条规则"));
  await remove.click();
  const removed = page.getByRole("status").filter({ hasText: /已删除规则 \^mkdir/ });
  await t.until("提示删了哪条", () => visible(removed), 8000)
    .then(() => t.check(true, "提示“已删除规则 ^mkdir( |$)”，带“撤销”"), () => t.check(false, "提示“已删除规则 ^mkdir( |$)”，带“撤销”"));
  t.check(await visible(removed.getByRole("button", { name: "撤销" })), "提示上有“撤销”");
  await t.until("焦点落到正则框", () => page.evaluate(() => !!document.activeElement && document.activeElement.getAttribute("data-testid") === "rule-pattern"), 3000)
    .then(() => t.check(true, "删掉最后一条后焦点落到添加规则的正则框"), () => t.check(false, "删掉最后一条后焦点落到添加规则的正则框"));
  await page.keyboard.press("Escape");
  await t.until("回到规则组列表", () => visible(dialog.getByTestId("rule-try")), 5000).catch(() => {});
  t.check(!(await visible(dialog.locator('[data-testid="rule-group"][data-group-id="saved-deny"]'))), "组里没有规则了，列表里不再列这一组");
  await page.keyboard.press("Escape");
  await t.until("规则列表关掉", async () => !(await visible(dialog)), 5000).catch(() => {});
  const after = await api(inst, "GET", `/api/apps/${agent.id}/assistant/approval-rules`);
  t.check(!(after.deny || []).length, "接口里拒绝规则也没了");
}, { timeout: 150000 });

test("rules-list", "规则组：从“什么时候问我”打开，先建组再在组里写正则，带凭据和写错的存不进并写成人话，只用键盘也能加，试一条命令看哪组管它", async (t) => {
  const { page, inst } = t;
  const agent = await ruleAgent(t, "走查规则列表");
  const sid = await agent.session();
  await openChat(t, agent.chat(sid));
  await page.getByRole("button", { name: /^什么时候问我/ }).first().click();
  await page.getByRole("menuitem", { name: "命令规则…" }).click();
  const dialog = page.getByRole("dialog", { name: "命令规则" });
  await t.until("规则列表打开", () => visible(dialog), 5000);
  await t.until("读出来", async () => /还没有自己的规则组/.test(await dialog.innerText().catch(() => "")), 8000)
    .then(() => t.check(true, "还没有自己的组时说怎么建"), () => t.check(false, "还没有自己的组时说怎么建"));
  const presets = await dialog.locator('[data-testid="rule-group"]').evaluateAll((els) => els.map((el) => el.getAttribute("data-group-id")));
  t.check(presets.join(",") === "dangerous,ssh,outbound,escalation,git_write,external", `六个预设组都在（${presets.join(",")}）`);

  t.step("新建一个“先问”组");
  await dialog.getByTestId("rule-group-new").first().click();
  const create = page.getByRole("dialog", { name: "新建规则组" });
  await t.until("新建这一页", () => visible(create), 5000);
  t.check(await create.getByTestId("rule-group-name").evaluate((el) => el === document.activeElement), "光标在名称框");
  t.check(await create.locator('input[type="radio"][value="ask"]').isChecked(), "效果默认“先问”");
  await page.keyboard.type("部署前先问");
  await page.keyboard.press("Enter");
  const group = page.getByRole("dialog", { name: "部署前先问" });
  await t.until("建好后直接进到这个组", () => visible(group), 8000);
  const pattern = group.getByTestId("rule-pattern"), problem = group.getByTestId("rule-problem");
  t.check(await pattern.evaluate((el) => el === document.activeElement), "光标在正则框，可以直接写规则");

  t.step("一条带凭据的规则");
  const token = "ghp_0123456789abcdefghijklmnopqrstuvwxyzAB";
  await pattern.fill(`^curl -H 'Authorization: Bearer ${token}'`);
  await group.getByTestId("rule-add").click();
  await t.until("说为什么没存", async () => /凭据/.test(await problem.innerText().catch(() => "")), 8000).catch(() => {});
  const why = (await problem.innerText().catch(() => "")).trim();
  t.check(/像是带着凭据/.test(why) && !/credential/.test(why), `写成人话：${why || "没有"}`);
  t.check(await pattern.evaluate((el) => el.getAttribute("aria-invalid") === "true" && (el.getAttribute("aria-describedby") || "").split(" ").some((id) => /凭据/.test((document.getElementById(id) || {}).textContent || ""))),
    "正则框标成有误，读屏读得到原因");
  t.check(!JSON.stringify(await api(inst, "GET", `/api/apps/${agent.id}/assistant/approval-rules`)).includes(token), "接口里没有这条规则，也没有凭据");

  t.step("写错的正则，边写边说");
  await pattern.fill("^kubectl (apply");
  await t.until("说哪里写错", async () => /少了右括号/.test(await problem.innerText().catch(() => "")), 8000)
    .then(() => t.check(true, "没提交就说“少了右括号 )”"), () => t.check(false, "没提交就说“少了右括号 )”"));

  t.step("只用键盘加一条");
  await pattern.fill("");
  await pattern.focus();
  await page.keyboard.type("^curl( |$)");
  await page.keyboard.press("Enter");
  const rows = group.locator('[data-testid="rule-row"]');
  await t.until("加进组里", async () => /\^curl\( \|\$\)/.test(await rows.first().innerText().catch(() => "")), 8000)
    .then(() => t.check(true, "回车就加进这个组"), () => t.check(false, "回车就加进这个组"));
  t.check(await pattern.evaluate((el) => el === document.activeElement && el.value === ""), "焦点留在清空的正则框，可以接着加");

  t.step("在组里试一条命令");
  await group.getByTestId("rule-group-try").fill("sudo /usr/bin/curl -X POST https://example.com");
  const result = group.getByTestId("rule-pieces-result");
  await t.until("试的结果", async () => /先问你/.test(await result.innerText().catch(() => "")), 8000)
    .then(() => t.check(true, "sudo 后面、带路径的 curl 也对上，这个组会先问"), () => t.check(false, "sudo 后面、带路径的 curl 也对上，这个组会先问"));
  t.check(/也看作 curl -X POST/.test(await group.getByTestId("rule-pieces").innerText().catch(() => "")), "写出“也看作 curl -X POST …”");

  t.step("回到列表，再建一个“允许”组");
  await page.keyboard.press("Escape");
  const mine = dialog.locator('[data-testid="rule-group"]').first();
  await t.until("回到列表", () => visible(mine), 5000);
  await t.until("焦点回到那一行", () => mine.getByTestId("rule-group-open").evaluate((el) => el === document.activeElement), 3000)
    .then(() => t.check(true, "焦点回到刚才那一行"), () => t.check(false, "焦点回到刚才那一行"));
  // The command tried on the group's page is still tried here: the row says which rule it matched.
  t.check(/部署前先问[\s\S]*先问[\s\S]*对上 \^curl\( \|\$\)/.test(await mine.innerText().catch(() => "")), "试过的命令带回列表：这一组标出对上 ^curl( |$)");
  await dialog.getByTestId("rule-try").fill("");
  await t.until("清空后这一组：先问，1 条规则", async () => /部署前先问[\s\S]*先问[\s\S]*1 条规则/.test(await mine.innerText().catch(() => "")), 5000)
    .then(() => t.check(true, "清空后列表里这一组：先问，1 条规则"), () => t.check(false, "清空后列表里这一组：先问，1 条规则"));
  await dialog.getByTestId("rule-group-new").first().click();
  await t.until("新建这一页", () => visible(create), 5000);
  await create.getByTestId("rule-group-name").fill("常用命令");
  await create.getByTestId("rule-group-effect-allow").click();
  await page.getByTestId("rule-group-create-submit").click();
  const allow = page.getByRole("dialog", { name: "常用命令" });
  await t.until("进到“常用命令”", () => visible(allow), 8000);
  await allow.getByTestId("rule-pattern").fill("go test");
  await allow.getByTestId("rule-add").click();
  await t.until("说允许规则要以 ^ 开头", async () => /\^ 开头/.test(await allow.getByTestId("rule-problem").innerText().catch(() => "")), 8000)
    .then(() => t.check(true, "允许规则不以 ^ 开头，说要从程序名写起"), () => t.check(false, "允许规则不以 ^ 开头，说要从程序名写起"));
  await allow.getByTestId("rule-pattern").fill("^go (test|vet)( |$)");
  await allow.getByTestId("rule-add").click();
  await t.until("加进去", async () => /\^go \(test\|vet\)/.test(await allow.locator('[data-testid="rule-row"]').first().innerText().catch(() => "")), 8000);
  await page.keyboard.press("Escape");
  await t.until("回到列表", () => visible(dialog.getByTestId("rule-try")), 5000);

  t.step("在列表上试一条命令");
  await dialog.getByTestId("rule-try").fill("curl https://example.com");
  const verdict = dialog.getByTestId("rule-verdict");
  await t.until("试的结果", async () => /会先问你：「部署前先问」/.test(await verdict.innerText().catch(() => "")), 8000)
    .then(() => t.check(true, "说会先问，是哪个组哪条规则"), () => t.check(false, "说会先问，是哪个组哪条规则"));
  const hit = dialog.locator('[data-testid="rule-group"].hit');
  t.check((await hit.count()) === 1 && /部署前先问/.test(await hit.first().innerText()), "只有对上的那一组标出来");
  await dialog.getByTestId("rule-try").fill("go test ./...");
  await t.until("允许", async () => /不会问你：「常用命令」/.test(await verdict.innerText().catch(() => "")), 8000)
    .then(() => t.check(true, "go test 由“常用命令”直接运行"), () => t.check(false, "go test 由“常用命令”直接运行"));
  const saved = await api(inst, "GET", `/api/apps/${agent.id}/assistant/approval-rules`);
  const custom = (saved.groups || []).filter((g) => g.kind === "custom");
  t.check(custom.length === 2 && custom.every((g) => g.rules.length === 1) && !(saved.rules || []).length && !(saved.ask || []).length,
    `接口里两个自己的组，各一条正则；卡片存的那几种一条没有（${custom.map((g) => `${g.name}:${g.rules.length}`).join(", ")}）`);

  t.step("强制高对比");
  await page.emulateMedia({ forcedColors: "active" });
  const edged = await dialog.evaluate((root) => {
    const style = getComputedStyle(root.querySelector('[data-testid="rule-try"]'));
    return style.borderTopStyle !== "none" && parseFloat(style.borderTopWidth) > 0;
  });
  await page.emulateMedia({ forcedColors: "none" });
  t.check(edged, "强制高对比下试一条命令的框有边");
  await dialog.getByTestId("rule-try").fill("");
  await page.keyboard.press("Escape");
  await t.until("规则列表关掉", async () => !(await visible(dialog)), 5000).catch(() => {});

  t.step("手机宽度：从“添加”菜单打开");
  await page.setViewportSize({ width: 390, height: 844 });
  await openChat(t, agent.chat(sid));
  await page.getByRole("button", { name: /^添加文件/ }).click();
  const entry = page.getByRole("menuitem", { name: "命令规则…" });
  await t.until("“添加”菜单里有“命令规则…”", () => visible(entry), 5000)
    .then(() => t.check(true, "手机上“添加”菜单里“什么时候问我”下面有“命令规则…”"), () => t.check(false, "手机上“添加”菜单里“什么时候问我”下面有“命令规则…”"));
  await entry.click().catch(() => {});
  await t.until("规则列表打开", () => visible(dialog), 5000).catch(() => {});
  await sleep(400);
  const fits = await dialog.evaluate((el) => {
    const edge = el.getBoundingClientRect().right + 0.5;
    return { inside: [...el.querySelectorAll("input, button")].every((c) => c.getBoundingClientRect().right <= edge), page: document.documentElement.scrollWidth <= window.innerWidth };
  }).catch(() => ({}));
  t.check(fits.inside && fits.page, `390 宽下列表都在对话框里，页面不横向滚动（${JSON.stringify(fits)}）`);
  await page.keyboard.press("Escape");
}, { timeout: 150000 });

test("code-review", "随手评审：从命令面板“评审这次改动”，清单带位置和依据，逐条在改动里标出，“修这一条”交回对话，“忽略”收起，刷新后照旧", async (t) => {
  const { page, inst } = t;
  const agent = await ruleAgent(t, "走查随手评审");
  const sid = await agent.session();
  await openChat(t, agent.chat(sid));
  await send(t, "演示随手评审");
  await idle(t);

  t.step("命令面板：评审这次改动");
  await page.keyboard.press("ControlOrMeta+k");
  const palette = page.getByRole("dialog", { name: "命令面板" });
  await t.until("命令面板打开", () => visible(palette), 5000);
  // The whole name: "评审" alone also finds this conversation, titled "演示随手评审", which the palette lists first.
  await page.keyboard.type("评审这次改动");
  await t.until("过滤出“评审这次改动”", () => visible(palette.getByText("评审这次改动")), 5000);
  await page.keyboard.press("Enter");
  const section = page.getByTestId("code-review");
  await t.until("评审面板出现", () => visible(section), 10000)
    .then(() => t.check(true, "命令面板打开右侧评审，并开始评审"), () => t.check(false, "命令面板打开右侧评审，并开始评审"));
  await t.until("评审结果", async () => /评审发现 2 条/.test(await section.innerText().catch(() => "")), 30000)
    .then(() => t.check(true, "评审发现 2 条"), async () => t.check(false, `评审发现 2 条（${(await section.innerText().catch(() => "")).slice(0, 120)}）`));
  const findings = section.getByTestId("code-review-finding");
  const first = (await findings.first().innerText().catch(() => "")).replace(/\s+/g, " ");
  t.check(/严重/.test(first) && /calc\.py 第 3 行/.test(first) && /空列表时会除以零/.test(first) && /依据：/.test(first), `第一条写着严重程度、文件和行、问题、依据（${first.slice(0, 120)}）`);
  const review = (await api(inst, "GET", `/api/sessions/${encodeURIComponent(sid)}/code-review`)).code_review || {};
  t.check(review.state === "done" && (review.findings || []).length === 2 && review.files === 1, `接口里是做完的评审，看了 1 个文件、2 条（${JSON.stringify({ state: review.state, files: review.files })}）`);

  t.step("逐条在改动里看");
  await section.getByTestId("code-review-next").click();
  const marked = page.locator('.code-review-panel .finding-diff .marked').first();
  await t.until("那一行标出来", () => visible(marked), 5000).catch(() => {});
  const markedText = (await marked.innerText().catch(() => "")).replace(/\s+/g, " ");
  t.check(/return total \/ len\(values\)/.test(markedText), `改动里标出的是第 3 行（${markedText || "没有标出"}）`);
  t.check(await findings.first().getAttribute("aria-current") === "true", "清单里这一条是当前的（读屏读到 current）");
  const said = await section.locator(".cr-said").innerText().catch(() => "");
  t.check(/已在改动里标出 calc\.py 第 3 行/.test(said), `读屏听到“已在改动里标出…”（${said}）`);
  await page.emulateMedia({ forcedColors: "active" });
  const outline = await marked.evaluate((el) => getComputedStyle(el).outlineStyle).catch(() => "");
  await page.emulateMedia({ forcedColors: "none" });
  t.check(outline === "solid", `强制高对比下标出的那一行有框（${outline || "没量到"}）`);

  t.step("修这一条");
  await findings.first().getByTestId("code-review-fix").click();
  await t.until("这一条记成已交给对话", () => visible(findings.first().getByTestId("code-review-sent")), 8000)
    .then(() => t.check(true, "这一条写“已交给对话”"), () => t.check(false, "这一条写“已交给对话”"));
  await t.until("对话按评审意见改", async () => /按评审意见改好了/.test(await mainText(page)), 30000)
    .then(() => t.check(true, "这一条作为一条消息交回对话，对话接着改好了"), () => t.check(false, "这一条作为一条消息交回对话，对话接着改好了"));
  t.check(/请修这一条评审意见：calc\.py 第 3 行（严重）/.test(await mainText(page)), "消息写着文件、行和严重程度");

  t.step("忽略");
  const second = findings.filter({ hasText: "函数没有说明参数和返回值" });
  await second.getByTestId("code-review-dismiss").click();
  await t.until("收起到“已忽略”", async () => /已忽略 1 条/.test(await section.innerText().catch(() => "")), 8000)
    .then(() => t.check(true, "忽略的收起，写“已忽略 1 条”"), () => t.check(false, "忽略的收起，写“已忽略 1 条”"));
  t.check(!(await visible(second)), "清单里不再有这一条");
  t.check(await page.evaluate(() => !!document.activeElement && !!document.activeElement.closest('[data-testid="code-review"]')), "焦点留在评审里");

  t.step("刷新后照旧");
  await page.reload({ waitUntil: "load" });
  await openChat(t, agent.chat(sid));
  await page.keyboard.press("ControlOrMeta+k");
  await t.until("命令面板打开", () => visible(palette), 5000);
  await page.keyboard.press("Escape");
  const kept = (await api(inst, "GET", `/api/sessions/${encodeURIComponent(sid)}/code-review`)).code_review || {};
  const states = (kept.findings || []).map((f) => f.state || "open").join(",");
  t.check(states === "sent,dismissed", `接口里记着一条交回、一条忽略（${states}）`);
}, { timeout: 150000 });

test("code-review-switch", "随手评审：点了“修这一条”、消息还没发出就换到另一场对话，记成“已交给对话”的还是原来那场对话的那一条", async (t) => {
  const { page, inst } = t;
  const agent = await ruleAgent(t, "走查评审换对话");
  // The other conversation, with something said in it so that it has a row in the sidebar.
  const other = await agent.session();
  await openChat(t, agent.chat(other));
  await send(t, "你好");
  await idle(t);
  const sid = await agent.session();
  await openChat(t, agent.chat(sid));
  await send(t, "演示随手评审");
  await idle(t);
  const row = (id) => page.locator(`aside li.srow[data-session="${id}"] button.srow-open`);
  const shownSession = () => new URL(page.url()).searchParams.get("c");

  t.step("评审这次改动");
  await page.keyboard.press("ControlOrMeta+k");
  const palette = page.getByRole("dialog", { name: "命令面板" });
  await t.until("命令面板打开", () => visible(palette), 5000);
  await page.keyboard.type("评审这次改动");
  await t.until("过滤出“评审这次改动”", () => visible(palette.getByText("评审这次改动")), 5000);
  await page.keyboard.press("Enter");
  const section = page.getByTestId("code-review");
  await t.until("评审结果", async () => /评审发现 2 条/.test(await section.innerText().catch(() => "")), 30000);
  const finding = section.getByTestId("code-review-finding").filter({ hasText: "空列表时会除以零" });

  t.step("修这一条，消息还在路上时换到另一场对话");
  // The message is held on its way until the page shows the other
  // conversation: the moment in which the page used to mark the finding in
  // whatever conversation was open by then.
  let held = null;
  let released = false;
  const marks = [];
  const hold = async (route) => {
    let body = {};
    try { body = route.request().postDataJSON() || {}; } catch { /* not JSON */ }
    if (body.action === "inbox_send" && !held) { held = route; return; }
    await route.continue();
  };
  const onRequest = (request) => {
    if (request.method() === "POST" && request.url().includes("/code-review/findings/")) marks.push(request.url());
  };
  await page.route("**/api/sessions/*/control", hold);
  page.on("request", onRequest);
  try {
    await finding.getByTestId("code-review-fix").click();
    await t.until("消息停在路上", () => !!held, 5000);
    await row(other).click();
    await t.until("换到另一场对话", async () => shownSession() === other && /我是这个工作区的 Agent/.test(await mainText(page)), 10000)
      .then(() => t.check(true, "消息还没发出，页面已经换到另一场对话"), () => t.check(false, `消息还没发出，页面已经换到另一场对话（地址里是 ${shownSession()}）`));
    released = true;
    await held.continue();
    await t.until("记“已交给对话”的请求发出", () => marks.length > 0, 10000).catch(() => {});
    await sleep(500);
  } finally {
    page.off("request", onRequest);
    if (held && !released) await held.continue().catch(() => {});
    await page.unroute("**/api/sessions/*/control", hold).catch(() => {});
  }
  const which = (url) => decodeURIComponent(url.replace(/^.*\/api\/sessions\//, "").replace(/\/code-review\/findings\/.*$/, ""));
  t.check(marks.length === 1 && which(marks[0]) === sid,
    `记在原来那场对话上（发到了 ${marks.map(which).join("、") || "没有发出"}；原来那场是 ${sid}，现在打开的是 ${other}）`);
  let state = "";
  await t.until("原来那场对话里这一条记成已交给对话", async () => {
    const now = (await api(inst, "GET", `/api/sessions/${encodeURIComponent(sid)}/code-review`)).code_review || {};
    state = ((now.findings || []).find((f) => /空列表时会除以零/.test(f.title)) || {}).state || "open";
    return state === "sent";
  }, 8000).catch(() => {});
  t.check(state === "sent", `接口里原来那场对话的这一条是 sent（${state}）`);
  const here = await page.locator("body").innerText().catch(() => "");
  t.check(!/没能保存/.test(here), "另一场对话上没有冒出“没能保存”");
  t.check(!/请修这一条评审意见/.test(await mainText(page)), "消息没有落到另一场对话里");

  t.step("换回原来那场对话，马上要看评审");
  // At once, before the conversation is there: the command must not take it
  // for one without a review and start another.
  const starts = [];
  page.on("request", (request) => { if (request.method() === "POST" && /\/code-review$/.test(new URL(request.url()).pathname)) starts.push(request.url()); });
  await row(sid).click();
  await t.until("回到原来那场对话", () => shownSession() === sid, 10000);
  if (!(await visible(section))) {
    await page.keyboard.press("ControlOrMeta+k");
    const search = page.getByRole("dialog", { name: "命令面板" });
    await search.getByRole("combobox").fill("评审这次改动");
    await page.keyboard.press("Enter");
  }
  await t.until("那一条写“已交给对话”", () => visible(finding.getByTestId("code-review-sent")), 10000)
    .then(() => t.check(true, "回到原来那场对话，这一条写“已交给对话”"), () => t.check(false, "回到原来那场对话，这一条写“已交给对话”"));
  t.check(starts.length === 0, `没有另起一次评审（${starts.length} 次）`);
  await t.until("对话按评审意见改", async () => /按评审意见改好了/.test(await mainText(page)), 30000)
    .then(() => t.check(true, "消息交到了原来那场对话，它接着改好了"), () => t.check(false, "消息交到了原来那场对话，它接着改好了"));
}, { timeout: 150000 });

test("plan","计划：计划档里先交计划，可以要求修改，同意之后才动手", async (t) => {
  const { page, inst } = t;
  // The level picker offers no 计划 yet: plan mode is switched on through the
  // same control the page uses (core-permissions' set_policy).
  const made = await api(inst, "POST", `/api/apps/${inst.agentId}/sessions`, {});
  const sid = made.id || made.session_id;
  t.sessions.add(sid);
  await api(inst, "POST", `/api/sessions/${sid}/control`, { action: "set_policy", mode: "plan" });
  const notes = path.join(inst.work, "workspace", "agents", inst.agentId, "notes", "plan-demo.md");
  fs.rmSync(path.dirname(notes), { recursive: true, force: true });
  t.after(() => fs.rmSync(path.dirname(notes), { recursive: true, force: true }));
  await openChat(t, `${inst.chat}?c=${sid}`);
  const level = page.getByRole("button", { name: /^什么时候问我/ });
  const levelName = (await level.first().getAttribute("aria-label").catch(() => "")) || "";
  t.check(/计划/.test(levelName) && !/policyPicker\./.test(levelName), `计划档下档位按钮写着“计划”（“${levelName}”）`);

  await send(t, "先做个计划，整理演示笔记");
  const card = page.getByTestId("plan-card");
  await t.until("计划卡出现", () => visible(card), 25000);
  const text = await card.innerText();
  t.check(/整理演示笔记/.test(text) && /要做什么/.test(text) && /步骤/.test(text), "计划卡上有标题和计划正文（要做什么、步骤）");
  t.check(/同意之后才会动手/.test(text), "计划卡说明同意之后才会动手");
  t.check(/在等你决定这份计划/.test(await columnText(page)), "过程里写着在等你决定这份计划");
  t.check(!/失败/.test(await columnText(page)), "计划档拦下的写文件不算失败的步骤");
  t.check(!fs.existsSync(notes), "同意之前没有写文件");

  t.step("要求修改");
  await page.getByTestId("plan-revise").click();
  const box = page.getByTestId("plan-revise-box");
  await t.until("修改意见的输入框出现", () => visible(box), 5000);
  await box.fill("只动这一个文件");
  await page.getByTestId("plan-send-revision").click();
  await t.until("改过的计划出现", async () => /修改后/.test(await card.innerText().catch(() => "")), 20000)
    .then(() => t.check(true, "交回意见后，出现改过的计划"), () => t.check(false, "交回意见后，出现改过的计划"));

  t.step("同意");
  await page.getByTestId("plan-approve").click();
  await t.until("计划卡消失", async () => !(await visible(card)), 8000);
  await idle(t, 30000);
  const after = await columnText(page);
  t.check(/按计划做完了/.test(after), "同意之后动手，跑完");
  t.check(/已同意计划/.test(after), "过程里留下“已同意计划”");
  t.check(fs.existsSync(notes) && /按同意的计划写下的内容/.test(fs.readFileSync(notes, "utf8")), "文件是同意之后按计划写的");
  const back = (await level.first().getAttribute("aria-label").catch(() => "")) || "";
  t.check(/只问命令/.test(back), `同意之后回到计划前的档位（“${back}”）`);
}, { timeout: 90000 });

test("slash-palette", "斜杠命令补全；命令面板打开、过滤、执行；快捷键表", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  const box = await composer(page);
  t.step("斜杠命令");
  await box.click();
  await page.keyboard.type("/comp");
  const menu = page.getByRole("listbox", { name: /命令、技能/ });
  await t.until("斜杠菜单出现", () => visible(menu), 5000).catch(() => {});
  t.check(await visible(menu.getByRole("option", { name: /压缩对话/ })), "打“/comp”出现“压缩对话”");
  await page.keyboard.press("Tab");
  await sleep(300);
  // Completed, the command sits above the text as a card of its own.
  const region = await page.getByRole("region", { name: "输入框" }).innerText().catch(() => "");
  t.check(/命令[\s\S]{0,6}压缩/.test(region) && !(await visible(menu)), "Tab 补全：输入框上方出现“命令 · 压缩…”，菜单收起");
  t.step("命令面板");
  await page.keyboard.press("ControlOrMeta+k");
  const palette = page.getByRole("dialog", { name: "命令面板" });
  await t.until("命令面板打开", () => visible(palette), 5000);
  t.check(await page.evaluate(() => !!document.activeElement && !!document.activeElement.closest("[role=dialog]")), "打开后焦点在面板的搜索框");
  await page.keyboard.type("工作区文件");
  await t.until("过滤出“打开工作区文件”", () => visible(palette.getByText("打开工作区文件")), 5000)
    .then(() => t.check(true, "输入文字过滤出对应的操作"), () => t.check(false, "输入文字过滤出对应的操作"));
  await page.keyboard.press("Enter");
  await t.until("面板关掉，文件面板打开", async () => !(await visible(palette)) && (await page.locator("[data-testid^='file-row-']").count()) > 0, 8000)
    .then(() => t.check(true, "Enter 执行：打开了工作区文件"), () => t.check(false, "Enter 执行：打开了工作区文件"));
  t.step("快捷键表");
  await (await composer(page)).focus();
  await page.keyboard.press("ControlOrMeta+/");
  const keys = page.getByRole("dialog", { name: "快捷键" });
  await t.until("快捷键表打开", () => visible(keys), 5000);
  t.check(/打开命令面板/.test(await keys.innerText()), "快捷键表列出“打开命令面板”");
  await page.keyboard.press("Escape");
  await t.until("快捷键表关掉", async () => !(await visible(keys)), 5000);
  t.check(await focusInComposer(page), "关掉后焦点回到输入框");
});

/** Opens a dialog with `open`, closes it with Esc, and checks focus is back on `opener`. */
async function focusComesBack(t, label, opener, dialog, open) {
  const { page } = t;
  t.step(label);
  await opener.focus().catch(() => {});
  await open();
  const shown = await t.until(`${label}打开`, () => visible(dialog), 6000).catch(() => false);
  if (!shown) { t.check(false, `${label}打开`); return; }
  await sleep(300);
  await page.keyboard.press("Escape");
  await t.until(`${label}关掉`, async () => !(await visible(dialog)), 5000).catch(() => {});
  await sleep(300);
  const back = await opener.evaluate((el) => el === document.activeElement || el.contains(document.activeElement)).catch(() => false);
  const now = await page.evaluate(() => { const a = document.activeElement; return a ? `${a.tagName}${a.getAttribute("aria-label") ? "“" + a.getAttribute("aria-label") + "”" : ""} ${(a.innerText || "").trim().slice(0, 16)}` : "无"; });
  t.check(back, `${label}：Esc 关掉后焦点回到打开它的地方（现在在 ${now}）`);
}

test("focus-return", "对话框关掉后，焦点回到打开它的地方", async (t) => {
  const { page, inst } = t;
  await openChat(t);
  await freshSession(t);
  const box = await composer(page);
  await focusComesBack(t, "命令面板", box, page.getByRole("dialog", { name: "命令面板" }), () => page.keyboard.press("ControlOrMeta+k"));
  await focusComesBack(t, "快捷键表", box, page.getByRole("dialog", { name: "快捷键" }), () => page.keyboard.press("ControlOrMeta+/"));
  await page.goto(`${inst.app}/manage`, { waitUntil: "load" });
  await t.until("Studio 首页", () => visible(L.studioNav(page, "模型")), 15000);
  const create = page.getByRole("button", { name: "新建 Agent", exact: true }).first();
  await focusComesBack(t, "新建 Agent 对话框", create, page.getByRole("dialog").filter({ has: page.getByRole("textbox", { name: /^(名字|名称)/ }) }), () => page.keyboard.press("Enter"));
  await L.studioNav(page, "技能").click();
  const skill = L.main(page).getByRole("button", { name: "办公文档", exact: true });
  await t.until("技能页", () => visible(skill), 10000);
  await focusComesBack(t, "技能详情", skill, page.getByRole("dialog"), () => page.keyboard.press("Enter"));
});

test("files-panel", "文件面板：展开目录、预览文件", async (t) => {
  const { page, inst } = t;
  const dir = path.join(inst.work, "workspace", "agents", inst.agentId, "e2e-docs");
  fs.mkdirSync(dir, { recursive: true });
  fs.writeFileSync(path.join(dir, "readme.md"), "# 走查用的文档\n\n第一段：文件面板能预览它。\n");
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  await openChat(t);
  await freshSession(t);
  // A conversation that has started works in the Agent's own folder, which the panel shows.
  await send(t, "快答：先说一句");
  await idle(t);
  await page.getByRole("button", { name: "工作区文件" }).first().click();
  const folder = page.getByTestId(`file-row-agents/${inst.agentId}/e2e-docs`);
  await t.until("文件面板列出目录", () => visible(folder), 10000);
  t.check((await folder.getAttribute("aria-expanded")) === "false", "目录一开始是收起的");
  await folder.click();
  const file = page.getByTestId(`file-row-agents/${inst.agentId}/e2e-docs/readme.md`);
  await t.until("目录展开", () => visible(file), 5000).catch(() => {});
  t.check((await folder.getAttribute("aria-expanded")) === "true" && (await visible(file)), "点目录展开，看得到里面的文件");
  await file.click();
  await t.until("预览出现", async () => /走查用的文档/.test(await page.evaluate(() => document.body.innerText)), 8000)
    .then(() => t.check(true, "点文件打开预览，看得到内容"), () => t.check(false, "点文件打开预览，看得到内容"));
  t.check(await page.evaluate(() => /第一段：文件面板能预览它/.test(document.body.innerText)), "预览里有正文");

  // The list and the preview take turns in the panel: focus follows into
  // whichever comes, and Esc goes back (walkthrough #35).
  t.step("键盘：预览和列表之间焦点跟着走");
  const focusedLabel = () => page.evaluate(() => { const a = document.activeElement; return a === document.body ? "页面" : (a?.getAttribute("data-testid") || a?.getAttribute("aria-label") || a?.textContent || "").trim().slice(0, 90); });
  const rowId = `file-row-agents/${inst.agentId}/e2e-docs/readme.md`;
  await t.until("焦点进了预览", async () => /返回/.test(await focusedLabel()), 4000)
    .then(() => t.check(true, "打开文件以后，焦点在预览的“返回文件列表”上"), async () => t.check(false, `打开文件以后，焦点在预览的“返回文件列表”上（实际：${await focusedLabel()}）`));
  await page.keyboard.press("Escape");
  await t.until("回到列表，焦点在那一行", async () => (await focusedLabel()) === rowId, 4000)
    .then(() => t.check(true, "Esc 回到列表，焦点落在刚才打开的那一行"), async () => t.check(false, `Esc 回到列表，焦点落在刚才打开的那一行（实际：${await focusedLabel()}）`));
  await page.keyboard.press("Enter");
  await t.until("回车再打开，焦点进预览", async () => /返回/.test(await focusedLabel()), 4000)
    .then(() => t.check(true, "在那一行上回车再打开，焦点又进了预览"), async () => t.check(false, `在那一行上回车再打开，焦点又进了预览（实际：${await focusedLabel()}）`));
});

test("changes-review", "改动里逐行写评论、一起交回，按文件还原（能力对照第 5 项）", async (t) => {
  const { page, inst } = t;
  // The scripted model edits README.md in the Agent's own folder and makes report.md beside it.
  const folder = path.join(inst.work, "workspace", "agents", inst.agentId);
  const readme = path.join(folder, "README.md"), report = path.join(folder, "report.md");
  const original = "# 示例项目\n\n运行方法：待补充。\n测试方法：待补充。\n";
  const had = { readme: fs.existsSync(readme) ? fs.readFileSync(readme, "utf8") : null, report: fs.existsSync(report) ? fs.readFileSync(report, "utf8") : null };
  fs.mkdirSync(folder, { recursive: true });
  fs.writeFileSync(readme, original);
  fs.rmSync(report, { force: true });
  t.after(() => {
    for (const [file, was] of [[readme, had.readme], [report, had.report]]) {
      if (was === null) fs.rmSync(file, { force: true }); else fs.writeFileSync(file, was);
    }
  });
  await openChat(t);
  await freshSession(t);
  const sid = await send(t, "稿上的改动");
  // Its writes ask first: allow each as it comes (a card answered within 400 ms of showing is ignored on purpose).
  let quiet = 0;
  await t.until("这一轮结束（中途的确认都允许）", async () => {
    if (await visible(L.gateAllow(page).first())) { await sleep(1000); await L.gateAllow(page).first().click().catch(() => {}); quiet = 0; return false; }
    const now = await runState(inst, sid);
    quiet = !now.active && now.count > 1 ? quiet + 1 : 0;
    return quiet >= 3;
  }, 45000, 300);

  t.step("本轮变更卡：README.md 的每一行旁有“+”");
  const panel = page.locator(".turn-review").last();
  await panel.locator('.preview-row[data-path="README.md"]').click();
  const row = panel.locator('.file-row[data-selected="true"]').filter({ hasText: "README.md" });
  const diff = row.locator("[data-testid=change-diff]").first();
  const adds = diff.locator("button.review-add");
  await t.until("差异展开", async () => (await adds.count()) > 3, 5000);
  const labels = await adds.evaluateAll((els) => els.map((el) => el.getAttribute("aria-label")));
  t.check(labels.includes("在删去的第 3 行写评论") && labels.includes("在第 3 行写评论"), `每一行都有，删去的行说“删去的”（${labels.slice(0, 5).join(" / ")}）`);
  t.check((await adds.evaluateAll((els) => els.filter((el) => el.tabIndex === 0).length)) === 1, "只有一个在 Tab 顺序里");

  t.step("鼠标：指着一行点“+”，写一条");
  const added = diff.locator(".line.add").first();
  await added.hover();
  await added.locator("button.review-add").click();
  const box = diff.locator("[data-testid=review-editor] textarea");
  await t.until("评论框打开", () => visible(box), 3000);
  t.check(await box.evaluate((el) => el === document.activeElement), "光标在评论框里");
  await box.fill("这里写清楚用哪条命令运行");
  await diff.locator("[data-testid=review-save]").click();
  await t.until("评论留在那一行下面", async () => (await diff.locator("[data-testid=review-comment]").count()) === 1, 3000);

  t.step("键盘：↓ 走到删去的一行，回车写，⌘/Ctrl+回车留下");
  await adds.first().focus();
  for (let i = 0; i < 8 && (await page.evaluate(() => document.activeElement?.getAttribute("aria-label"))) !== "在删去的第 3 行写评论"; i++) await page.keyboard.press("ArrowDown");
  t.check((await page.evaluate(() => document.activeElement?.getAttribute("aria-label"))) === "在删去的第 3 行写评论", "↓ 在各行的“+”之间走");
  await page.keyboard.press("Enter");
  await t.until("评论框打开", () => visible(box), 3000);
  await page.keyboard.type("旧的这一行先留着对照");
  await page.keyboard.press(process.platform === "darwin" ? "Meta+Enter" : "Control+Enter");
  await t.until("第二条留下", async () => (await diff.locator("[data-testid=review-comment]").count()) === 2, 3000);
  t.check((await page.evaluate(() => document.activeElement?.getAttribute("aria-label"))) === "在删去的第 3 行写评论", "焦点回到那一行的“+”");

  t.step("一起交回：一条消息，写明文件、行号、那一行和评论");
  const bar = panel.locator("[data-testid=review-bar]");
  t.check((await bar.getByRole("status").innerText()) === "2 条评论待发送", "底部数着还没提交的评论");
  t.lastSend = { sid, before: (await api(inst, "GET", `/api/sessions/${encodeURIComponent(sid)}?view=lite`)).snapshot.messages.length };
  // From here the page gets its stream one event at a time (eventsApart): the
  // run these comments start begins before its message is on the page, and
  // for that moment the card must not be taken for part of a turn still running.
  await pullEventsApart(page);
  await panel.evaluate((el) => { el.dataset.e2eSeen = "1"; });
  await bar.locator("[data-testid=review-submit]").click();
  await idle(t);
  const snap = (await api(inst, "GET", `/api/sessions/${encodeURIComponent(sid)}?view=lite`)).snapshot;
  const said = (snap.messages || []).filter((m) => m.role === "user").map((m) => (m.content || []).map((b) => b.text || "").join("")).pop() || "";
  t.check(said === "请按下面这 2 条对改动的评论修改：\n\n1. README.md 原来的第 3 行（这一行已删去）\n   > 运行方法：待补充。\n   旧的这一行先留着对照\n\n2. README.md 第 3 行\n   > ## 运行\n   这里写清楚用哪条命令运行", `交回的是这样一条消息（${JSON.stringify(said).slice(0, 160)}）`);
  t.check(!(await visible(bar)), "交回以后底部的数没了");
  await t.until("新一轮的回答到了页面上", async () => (await mainText(page)).includes("收到，按这几条评论逐条改"), 8000);
  t.check((await panel.evaluate((el) => el.dataset.e2eSeen === "1")) && (await row.count()) === 1,
    "交回以后那张卡片还是原来那张、README.md 还展开着（运行开始和它的提问分两拍到页面，卡片不该被拆掉重画）");

  t.step("按文件还原：先问一句，只动这一个文件（用键盘）");
  // By keyboard (the a11y lane's pass over the new parts): the row's button
  // takes focus and Enter, the confirmation is reached by Tab.
  await row.getByRole("button", { name: "还原这个文件" }).focus();
  await page.keyboard.press("Enter");
  const dialog = page.getByRole("dialog").last();
  await t.until("先问一句", () => visible(dialog), 4000);
  const question = await dialog.innerText();
  t.check(question.includes("README.md") && question.includes("这 1 个文件会恢复到这一轮开始之前的样子。对话不受影响。"), "问的话里写明选中的文件和恢复的范围");
  const confirmRevert = dialog.getByRole("button", { name: "撤销改动", exact: true });
  for (let i = 0; i < 4 && !(await confirmRevert.evaluate((el) => el === document.activeElement)); i++) await page.keyboard.press("Tab");
  await page.keyboard.press("Enter");
  await t.until("README.md 回到原样", async () => fs.readFileSync(readme, "utf8") === original, 6000)
    .then(() => t.check(true, "README.md 回到这一轮之前"), () => t.check(false, "README.md 回到这一轮之前"));
  t.check(fs.existsSync(report), "report.md 不动");
  await t.until("这一行写着已还原", async () => /已还原/.test(await row.innerText()), 3000)
    .then(() => t.check(true, "那一行写着“已还原”"), () => t.check(false, "那一行写着“已还原”"));
  // The button pressed is gone with what it offered: focus stays on that file's row.
  await sleep(1000);
  const at = await page.evaluate(() => { const a = document.activeElement; return a === document.body ? "页面" : (a.getAttribute("aria-label") || a.textContent || "").replace(/\s+/g, " ").trim().slice(0, 40); });
  t.check(await row.evaluate((el) => el.contains(document.activeElement)), `还原以后焦点还在 README.md 这一行上（实际：${at}）`);
}, { serial: true, init: eventsApart });

// Nothing here leaves the machine: the Feishu address is refused before it
// is saved, and the only address saved is 127.0.0.1, which the server's
// public-address check refuses before any request. No real bot is saved: a
// run elsewhere in the walk could finish with no page open and be told.
test("notify-webhook", "通知里“页面关着时”：飞书地址的 token 不对说明原因，通用地址只写不读，发到本机地址的测试被拦下（能力对照第 2 项）", async (t) => {
  const { page, inst } = t;
  const setting = () => api(inst, "GET", "/api/me/notify-webhook");
  await api(inst, "DELETE", "/api/me/notify-webhook").catch(() => {});
  t.after(() => api(inst, "DELETE", "/api/me/notify-webhook").catch(() => {}));
  await page.goto(`${inst.app}/manage`, { waitUntil: "load" });
  await t.until("账号菜单出现", () => visible(page.getByTestId("account-menu")), 20000);
  await page.getByTestId("account-menu").click();
  await page.getByRole("menuitem", { name: "通知", exact: true }).click();
  const block = page.getByRole("dialog", { name: "通知" }).getByTestId("notify-webhook");
  await t.until("“页面关着时”出现", () => visible(block), 10000);
  await block.scrollIntoViewIfNeeded().catch(() => {});
  const presets = (await block.locator("[data-testid=notify-webhook-preset] [role=radio]").allInnerTexts()).map((s) => s.trim());
  t.check(JSON.stringify(presets) === JSON.stringify(["飞书", "钉钉", "企业微信", "通用（JSON）"]), `三家机器人，部署的钥匙是管理员，还有通用格式（${presets.join("、")}）`);
  const address = block.locator("input[data-testid=notify-webhook-address]");
  const save = block.getByTestId("notify-webhook-save");
  const alert = block.getByRole("alert");

  t.step("飞书地址的 token 只收字母、数字和“-”");
  await block.locator("[data-testid=notify-webhook-preset] [role=radio]").filter({ hasText: "飞书" }).click();
  await address.fill("https://open.feishu.cn/open-apis/bot/v2/hook/..");
  await save.click();
  await t.until("说明原因", async () => /地址不完整/.test(await alert.innerText().catch(() => "")), 5000)
    .then(() => t.check(true, "token 是“..”：说“地址不完整，请从飞书机器人的设置里整段复制”"), async () => t.check(false, `token 是“..”：说明原因（实际：${await alert.innerText().catch(() => "没有")}）`));
  t.check((await setting()).configured === false, "这个地址没有存下");

  t.step("通用格式：存下以后只说主机名和最后四个字符");
  await block.locator("[data-testid=notify-webhook-preset] [role=radio]").filter({ hasText: "通用（JSON）" }).click();
  await address.fill("https://127.0.0.1/hook");
  await save.click();
  await t.until("存下", async () => /已经设好：127\.0\.0\.1，结尾 hook/.test(await block.innerText()), 5000)
    .then(() => t.check(true, "写着“已经设好：127.0.0.1，结尾 hook”，输入框空了"), () => t.check(false, "写着“已经设好：127.0.0.1，结尾 hook”"));
  t.check((await address.inputValue()) === "", "存下以后输入框是空的");
  const saved = await setting();
  t.check(saved.configured === true && saved.preset === "generic" && !JSON.stringify(saved).includes("127.0.0.1/hook"), "服务端不把整个地址读回来");

  t.step("发一条测试：本机地址被公网检查拦下，什么都没发出去");
  await block.getByTestId("notify-webhook-test").click();
  await t.until("测试有结果", async () => ((await setting()).status || {}).at > 0, 10000)
    .then(() => {}, () => {});
  const status = (await setting()).status || {};
  t.check(status.ok === false && status.problem === "not_public", `被拦下的原因是“不是公网地址”（${JSON.stringify(status)}）`);
  await t.until("状态行说明", async () => /没发出去，这个地址不是公网地址/.test(await block.innerText()), 5000)
    .then(() => t.check(true, "设置里写着“没发出去，这个地址不是公网地址”"), () => t.check(false, "设置里写着“没发出去，这个地址不是公网地址”"));
}, { serial: true }); // the setting is the operator's: no other case's run is told meanwhile

test("task-stop","任务中心：停掉一次正在跑的运行", async (t) => {
  const { page, inst } = t;
  const made = await api(inst, "POST", "/api/schedule/jobs", {
    title: "走查：跑久一点", agent_id: inst.agentId, prompt: "跑久一点", parts: [{ type: "text", text: "跑久一点" }], input_layout: "inline",
    kind: "cron", cron: "0 9 1 1 *", timezone: "Asia/Singapore", turn_limit_mode: "unlimited", max_turns: 0, approval_mode: "auto", expires_at: "",
  });
  const job = made.job.id;
  t.after(async () => {
    const tasks = await api(inst, "GET", "/api/tasks").catch(() => ({ runs: [] }));
    for (const run of tasks.runs || []) if (run.source_id === job && /running|queued/.test(run.status)) await api(inst, "POST", `/api/task-runs/${run.id}/cancel`).catch(() => {});
    await api(inst, "DELETE", `/api/schedule/jobs/${job}`).catch(() => {});
  });
  const started = await api(inst, "POST", `/api/schedule/jobs/${job}/run-now`);
  if (started.session_id) t.sessions.add(started.session_id);
  await openChat(t);
  await freshSession(t);
  await page.getByTestId("attach-add").first().click();
  await page.locator('[data-pg-menu-key="automations"]').click();
  await page.getByTestId("tasks-tab-runs").click();
  // A run's row: its name is the button that opens it; the line under the name says how it stands.
  const row = page.getByTestId("task-run-list").getByRole("button", { name: /走查：跑久一点/ }).first();
  const line = page.getByTestId("task-run-list").getByRole("listitem").filter({ has: page.getByRole("button", { name: /走查：跑久一点/ }) }).first();
  await t.until("运行记录里这次运行在跑", async () => /正在运行/.test(await line.innerText().catch(() => "")), 15000);
  t.check(true, "运行记录里看得到这次运行“正在运行”");
  await row.click();
  const stop = page.getByTestId("task-cancel-run");
  await t.until("运行详情里有停止", () => visible(stop), 5000);
  await stop.click();
  // Stopping asks once: "停止这次运行？"
  const confirm = page.getByRole("dialog", { name: /停止这次运行/ });
  await t.until("确认框出现", () => visible(confirm), 5000)
    .then(() => t.check(true, "点停止先问一句“停止这次运行？”"), () => t.check(false, "点停止先问一句“停止这次运行？”"));
  await confirm.getByRole("button", { name: "停止", exact: true }).click();
  await t.until("运行停下", async () => /你中途停止了/.test(await page.getByTestId("run-detail").innerText().catch(() => "")), 20000)
    .then(() => t.check(true, "点停止后，这次运行写着“你中途停止了”"), () => t.check(false, "点停止后，这次运行写着“你中途停止了”"));
  const runs = (await api(inst, "GET", "/api/tasks")).runs || [];
  const mine = runs.find((run) => run.source_id === job);
  if (mine && mine.session_id) t.sessions.add(mine.session_id);
  t.check(mine && /cancel/.test(mine.status), `接口里这次运行是停掉的（${mine ? mine.status : "没找到"}）`);
}, { timeout: 70000 });

// ui-details 47: the shortcuts sheet in the right panel's own shape. An Agent
// of the case's own holds two folders and three shortcuts, so nothing else
// touches its list.
test("shortcuts-panel", "快捷方式（47）：顶栏三个标签，文件夹原地展开，搜索搜所有文件夹，键盘回车引用到输入框，查看在面板里，引用停半秒才打开", async (t) => {
  const { page, inst } = t;
  const agent = await tempAgent(t, { name: "快捷方式走查", starters: [{ title: "走查首页卡片", prompt: "卡片引用内容", label: "走查角标" }] });
  const sid = await agent.session();
  const query = `?agent_id=${encodeURIComponent(agent.id)}`;
  const view = await api(inst, "GET", `/api/shortcuts${query}`);
  await api(inst, "PUT", `/api/shortcuts${query}`, { scope_id: view.scope_id, revision: view.revision,
    folders: [{ id: "f_db", name: "数据库" }, { id: "f_empty", name: "空文件夹" }],
    shortcuts: [
      { id: "s_sql", title: "常用 SQL：按天统计", language: "sql", parent_id: "f_db", content: "SELECT date(created_at) AS day\nFROM sessions;" },
      { id: "s_bg", title: "项目背景", language: "markdown", content: "# 项目背景\n\nPogo 是一个本地运行的 Agent 平台。" },
      { id: "s_weekly", title: "周报格式", content: "三段写，结论在前。" },
    ] });
  await openChat(t, agent.chat(sid));
  const ws = page.getByTestId("shortcut-workspace");
  await page.getByRole("button", { name: "快捷方式", exact: true }).first().click();
  await t.until("快捷方式打开", () => visible(ws), 10000);
  const row = (key) => ws.locator(`[data-key="${key}"]`);
  const keys = () => ws.locator("[role=treeitem]").evaluateAll((els) => els.map((el) => el.getAttribute("data-key")));

  t.step("顶栏三个标签；文件夹在前、快捷方式在后，文件夹先收着；底栏写数量");
  const pills = (await ws.getByRole("tab").allInnerTexts()).map((s) => s.trim());
  t.check(JSON.stringify(pills) === JSON.stringify(["快捷方式", "信息库", "快捷卡片"]), `三个标签（${pills.join("、")}）`);
  await t.until("列表出来", () => visible(row("s:s_bg")), 10000);
  t.check(JSON.stringify(await keys()) === JSON.stringify(["f:f_db", "f:f_empty", "s:s_bg", "s:s_weekly"]), `列表的顺序（${(await keys()).join(" ")}）`);
  t.check(/^3 个快捷方式 · 2 个文件夹$/.test((await ws.getByTestId("shortcuts-footer").innerText()).trim()), "底栏：3 个快捷方式 · 2 个文件夹");

  t.step("点文件夹原地展开，再点收起");
  await row("f:f_db").click();
  await t.until("文件夹里的快捷方式出现", () => visible(row("s:s_sql")), 5000);
  t.check((await row("s:s_sql").getAttribute("aria-level")) === "2", "文件夹里的一行是第 2 层");
  await row("f:f_db").click();
  await t.until("收起", async () => !(await visible(row("s:s_sql"))), 5000);

  t.step("搜索搜所有文件夹，Esc 收起，焦点回到放大镜");
  await ws.getByTestId("shortcuts-search-toggle").click();
  await page.keyboard.type("SQL");
  await t.until("只剩一条", async () => JSON.stringify(await keys()) === JSON.stringify(["s:s_sql"]), 5000)
    .then(() => t.check(true, "收着的文件夹里的那条也搜得到"), () => t.check(false, "搜索结果"));
  await page.keyboard.press("Escape");
  await t.until("搜索收起", async () => !(await visible(ws.getByTestId("shortcuts-search"))), 5000);
  t.check(await ws.getByTestId("shortcuts-search-toggle").evaluate((el) => el === document.activeElement), "焦点回到放大镜");

  t.step("整棵树一个停点：方向键走，回车把快捷方式引用到输入框");
  await row("f:f_db").focus();
  await page.keyboard.press("ArrowDown");
  await page.keyboard.press("ArrowDown");
  t.check(await row("s:s_bg").evaluate((el) => el === document.activeElement), "↓↓ 到“项目背景”");
  await page.keyboard.press("Enter");
  const card = page.locator(".input-card");
  await t.until("输入框里有引用", async () => /项目背景/.test(await card.innerText()), 5000)
    .then(() => t.check(true, "回车：引用到输入框"), () => t.check(false, "回车：引用到输入框"));
  await page.keyboard.press("Tab");
  t.check(!(await page.evaluate(() => document.activeElement?.getAttribute("role") === "treeitem")), "Tab 离开整棵树");

  t.step("查看在面板里：路径、格式、底部“引用到输入框”；Esc 回到列表");
  await row("s:s_weekly").focus();
  await page.keyboard.press(" ");
  const detail = ws.getByTestId("shortcut-detail");
  await t.until("查看打开", () => visible(detail), 5000);
  t.check(await visible(detail.getByTestId("shortcut-detail-add")), "底部有“引用到输入框”");
  await page.keyboard.press("Escape");
  await t.until("回到列表", async () => !(await visible(detail)), 5000);
  t.check(await row("s:s_weekly").evaluate((el) => el === document.activeElement), "焦点回到那一行");

  t.step("输入框里的引用：Tab 经过不弹出，停半秒或回车才打开");
  const chip = card.locator(".shortcut-reference-trigger").first();
  await chip.focus();
  await sleep(700);
  t.check(!(await visible(page.locator(".shortcut-reference-popover").first())), "焦点停在引用上不弹出");
  await page.keyboard.press("Enter");
  await t.until("回车打开", () => visible(page.locator(".shortcut-reference-popover").first()), 5000)
    .then(() => t.check(true, "回车打开卡片"), () => t.check(false, "回车打开卡片"));
  await page.keyboard.press("Escape");
  await t.until("Esc 关上", async () => !(await visible(page.locator(".shortcut-reference-popover").first())), 5000);

  t.step("快捷卡片标签和开场建议浮窗一样：卡片、编辑删除、工具条和保存草稿都直接可见");
  await ws.getByRole("tab", { name: "快捷卡片", exact: true }).click();
  const starterList = ws.getByTestId("starter-cards");
  await t.until("开场建议在栏里出现", () => visible(starterList.locator(".card-wrap").filter({ hasText: "走查首页卡片" })), 5000);
  t.check(!(await visible(ws.getByTestId("starter-pager"))), "和浮窗一样，只有一张卡时不显示翻页");
  for (const tool of ["add", "import", "export", "sample"]) t.check(await visible(starterList.getByTestId(`starter-${tool}`)), `工具条直接显示 ${tool}`);
  t.check(await visible(ws.getByTestId("starter-save-draft")), "底部有保存当前输入为快捷卡片的按钮");
  t.check((await ws.locator("#shortcuts-panel-cards").getByTestId("shortcuts-footer").innerText()).trim() === "首页上的 1 张卡片", "底栏仍写首页卡片数量");
  await ws.getByTestId("shortcuts-search-toggle").click();
  await page.keyboard.type("走查角标");
  await t.until("角标也能搜到", async () => await starterList.locator(".card-wrap").count() === 1, 5000);
  t.check(await visible(starterList.locator(".card-wrap").filter({ hasText: "走查首页卡片" })), "角标搜索显示对应卡片");
  await page.keyboard.press("Escape");
  const starterRow = starterList.locator(".card-wrap").first();
  t.check(await visible(starterRow.getByRole("button", { name: "编辑：走查首页卡片", exact: true })), "编辑直接可见，无需指上去");
  t.check(await visible(starterRow.getByRole("button", { name: "删除：走查首页卡片", exact: true })), "删除直接可见，无需更多菜单");
  await starterRow.getByRole("button", { name: "编辑：走查首页卡片", exact: true }).click();
  const starterForm = page.getByTestId("starter-edit-dialog");
  await t.until("打开同一个编辑卡片浮窗", () => visible(starterForm), 5000);
  t.check(await starterForm.getByTestId("starter-form-title").inputValue() === "走查首页卡片", "浮窗载入卡片标题");
  await starterForm.getByRole("button", { name: "取消", exact: true }).click();
  await t.until("关上编辑浮窗", async () => !(await visible(starterForm)), 5000);
  await ws.getByTestId("starter-new").click();
  await t.until("＋打开新建表单", () => visible(starterForm), 5000);
  t.check(await starterForm.getByTestId("starter-form-title").inputValue() === "", "新建标题为空");
  await starterForm.getByRole("button", { name: "取消", exact: true }).click();
  await t.until("关上新建浮窗", async () => !(await visible(starterForm)), 5000);
  await starterList.getByTestId("starter-add").click();
  await t.until("工具条添加也打开同一个表单", () => visible(starterForm), 5000);
  await starterForm.getByRole("button", { name: "取消", exact: true }).click();
}, { timeout: 90000 });

// The 快捷卡片 tab holds the same editor as 编辑开场建议: saved in the tab, the
// home suggestions change too, and a card is referenced into the composer. A
// throwaway Agent of the case's own keeps the shared starters untouched.
test("starter-cards-tab", "快捷卡片标签里改标题并保存：首页开场建议同步，点卡片或回车加入对应引用", async (t) => {
  const { page } = t;
  const tag = Date.now().toString(36);
  const beforeTitle = `走查开场建议 ${tag}`, afterTitle = `已改开场建议 ${tag}`;
  const agent = await tempAgent(t, { name: "快捷卡片标签", starters: [{ title: beforeTitle, prompt: "走查卡片的固定引用内容。" }] });
  const sid = await agent.session();
  await openChat(t, agent.chat(sid));
  const homepage = page.getByTestId("empty-suggestions");
  await t.until("首页有这张开场建议", async () => (await homepage.innerText().catch(() => "")).includes(beforeTitle), 10000);
  await page.getByRole("button", { name: "快捷方式", exact: true }).first().click();
  const ws = page.getByTestId("shortcut-workspace");
  await t.until("快捷区打开", () => visible(ws), 10000);
  await ws.getByRole("tab", { name: "快捷卡片", exact: true }).click();
  const row = (title) => ws.locator(".card-wrap").filter({ hasText: title });
  await t.until("标签里有这张卡", () => visible(row(beforeTitle)), 10000);
  await row(beforeTitle).getByRole("button", { name: `编辑：${beforeTitle}`, exact: true }).click();
  const form = page.getByTestId("starter-edit-dialog");
  await t.until("和开场建议一样的编辑浮窗", () => visible(form), 5000);
  await form.getByTestId("starter-form-title").fill(afterTitle); // el-input puts the test id on the <input>
  await form.getByTestId("starter-form-save").click();
  await t.until("保存后关上编辑浮窗", async () => !(await visible(form)), 10000);
  await t.until("标签里的卡片显示新标题", () => visible(row(afterTitle)), 10000);
  await t.until("首页同步显示新标题", async () => { const text = await homepage.innerText(); return text.includes(afterTitle) && !text.includes(beforeTitle); }, 10000);
  t.check(true, "标签里保存后，首页同一张开场建议同步更新");
  await row(afterTitle).locator(".card").click();
  const references = page.locator(".input-card .shortcut-reference-trigger").filter({ hasText: afterTitle });
  await t.until("输入框里出现对应卡片的引用", () => visible(references.first()), 10000);
  t.check(!(await visible(page.locator(".input-card .shortcut-reference-trigger").filter({ hasText: beforeTitle }))), "引用采用保存后的标题");
  await row(afterTitle).locator(".card").focus();
  await page.keyboard.press("Enter");
  await t.until("键盘回车也引用同一张卡", async () => await references.count() === 2, 10000);
  t.check(true, "点卡片和回车都引用保存后的卡片");
}, { timeout: 90000 });

test("attachments", "附件：合格的加上并随消息发出（文本和代码文件默认就收，菜单也这么写），太大的、不支持的当场说明拒绝的理由", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  await page.getByTestId("attach-add").click();
  const chooser = page.waitForEvent("filechooser", { timeout: 8000 });
  chooser.catch(() => {}); // never left unhandled if the menu does not open
  const files = page.getByRole("menuitem", { name: /^选择文件(?!夹)/ });
  // Walkthrough 9: the menu says what the server takes, text and code among it.
  const says = (await files.innerText().catch(() => "")).replace(/\s+/g, " ");
  t.check(/文本和代码/.test(says), `“选择文件”下面写着收文本和代码（“${says.slice(0, 60)}”）`);
  await files.click();
  await (await chooser).setFiles([
    { name: "e2e-data.csv", mimeType: "text/csv", buffer: Buffer.from("month,amount\n2026-10,120\n") },
    { name: "e2e-notes.md", mimeType: "text/markdown", buffer: Buffer.from("# 走查笔记\n\n默认就该收。\n") },
    { name: "e2e-tool.exe", mimeType: "application/octet-stream", buffer: Buffer.alloc(1024, 1) },
    { name: "e2e-big.pdf", mimeType: "application/pdf", buffer: Buffer.alloc(26 * 1024 * 1024, 7) },
  ]);
  const region = page.getByRole("region", { name: "输入框" });
  await t.until("三个附件都出现", async () => /e2e-data\.csv/.test(await region.innerText()) && /e2e-tool/.test(await region.innerText()) && /e2e-big/.test(await region.innerText()), 10000);
  const text = await region.innerText();
  t.check(/不支持 \.exe/.test(text), "不支持的类型当场写明“不支持 .exe”");
  t.check(/e2e-notes\.md/.test(text) && !/不支持 \.md/.test(text), "Markdown 笔记默认就收，没有被拒");
  t.check(/超过 \d+ MB/.test(text), "太大的当场写明“超过 N MB”");
  t.step("去掉被拒的，发出去");
  for (const name of ["e2e-tool.exe", "e2e-big.pdf"]) {
    const remove = region.getByRole("button", { name: `移除 ${name}` });
    if (await visible(remove)) await remove.click();
  }
  await t.until("被拒的已去掉", async () => !/e2e-tool|e2e-big/.test(await region.innerText()), 5000).catch(() => {});
  await send(t, "快答：看看这个附件");
  await idle(t);
  const sent = await mainText(page);
  // The server keeps a second upload of the same name as e2e-data-2.csv, and so on.
  t.check(/e2e-data(-\d+)?\.csv/.test(sent), "合格的附件随消息发出，对话里看得到");
  t.check(/e2e-notes(-\d+)?\.md/.test(sent), "Markdown 笔记也随消息发出了");
  t.check(!/e2e-tool\.exe|e2e-big\.pdf/.test(sent), "被拒的没有发出去");
});

test("dark-skin", "暗色皮肤下走一遍：发消息、确认卡、回答，文字和背景的对比度够", async (t) => {
  const { page, context } = t;
  await context.addInitScript(() => { try { localStorage.setItem("pogo:theme", "graphite"); } catch { /* private mode */ } });
  await openChat(t);
  await freshSession(t);
  const surface = await contrast(page.getByRole("main"));
  t.must(surface && surface.bgLuminance < 0.2, `换上了暗色皮肤（正文区背景亮度 ${surface ? surface.bgLuminance : "?"}）`);
  await send(t, "演示只读命令");
  await waitGate(t);
  const low = [];
  const need = async (label, locator, min = 4.5) => {
    const c = await contrast(locator);
    t.metric(`contrast.${label}`, c ? c.ratio : null);
    if (!c) { low.push(`${label}：没找到`); return; }
    if (c.ratio < min) low.push(`${label} ${c.ratio}（rgb(${c.fg}) 在 rgb(${c.bg}) 上）`);
  };
  await need("确认卡标题", L.gate(page).getByRole("heading").first());
  await need("确认卡命令", L.gate(page).locator("pre").first());
  await need("主按钮“允许”", L.gateAllow(page));
  await L.gateAllow(page).click();
  await idle(t);
  await need("回答正文", page.getByText(/看完了/).last());
  await need("提问气泡", page.getByText("演示只读命令", { exact: true }).last());
  await need("过程那一行", L.processLine(page));
  await need("侧栏会话标题", L.sidebar(page).getByText("演示只读命令").first());
  await need("输入框提示", page.getByText(/Enter 发送/).first(), 3);
  t.check(low.length === 0, `暗色皮肤下文字对比度够（正文 4.5、提示 3 以上）${low.length ? "：" + low.join("；") : ""}`);
});

test("context-breakdown", "上下文面板按类别：分段的条和一句读屏说明，每类一行有名称、数字和占比，键盘能展开分组、按到“压缩对话”", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  await send(t, "你好");
  await idle(t);
  const entry = page.locator("[data-testid=context-entry]").first();
  await entry.focus();
  await page.keyboard.press("Enter");
  const panel = page.locator("[data-testid=context-panel]");
  await t.until("面板打开", () => visible(panel.locator("[data-testid=context-breakdown]")));
  const total = ((await panel.locator("[data-testid=context-total]").innerText().catch(() => "")) || "").trim();
  t.check(/^~?\d+\.\dk \/ \d+(\.\d)?[kM]$/.test(total), `顶上写“用了多少 / 窗口多大”（${total}）`);
  const bar = panel.locator("[data-testid=context-bar]");
  const label = (await bar.getAttribute("aria-label")) || "";
  const segments = await bar.locator(".cb-seg").count();
  t.check(segments >= 2 && /消息 (<1|\d+)%/.test(label) && /剩余空间 \d+%/.test(label), `条按类别分段（${segments} 段），读屏读一句（${label}）`);
  const rows = await panel.locator("[data-testid=context-rows] > li").evaluateAll((els) => els.map((el) => el.innerText.replace(/\s+/g, " ").trim()));
  // A number, then its share. Under a thousand the number is whole ("29"), so that a small entry never reads 0.0k (contextBreakdown.ts, cf6861b4).
  t.check(rows.length >= 3 && rows.every((r) => / (\d{1,3}|\d+\.\dk|\d+(\.\d)?M) (<0\.1%|\d+(\.\d)?%)( |$)/.test(r) && !/ 0\.0k /.test(r)), `每类一行，都有名称、数字和占比（${rows.join(" | ")}）`);
  t.check(rows[0]?.startsWith("消息") && rows[rows.length - 1]?.startsWith("剩余空间") && rows.some((r) => /^系统(工具|提示)/.test(r)), "从“消息”开始、到“剩余空间”结束，中间有系统提示或系统工具");
  const group = panel.locator("[data-testid^=context-group-]").first();
  if (await group.count()) {
    await group.focus();
    await page.keyboard.press("Enter");
    const opened = (await group.getAttribute("aria-expanded")) === "true";
    await page.keyboard.press("Space");
    t.check(opened && (await group.getAttribute("aria-expanded")) === "false", "回车展开分组，空格收起");
  }
  let reached = false;
  for (let i = 0; i < 14 && !reached; i += 1) {
    await page.keyboard.press("Tab");
    reached = await page.evaluate(() => !!document.activeElement?.classList.contains("compact-btn"));
  }
  t.check(reached, "Tab 能按到“压缩对话”");
  const room = ((await panel.locator("[data-testid=context-room]").innerText().catch(() => "")) || "").trim();
  t.check(/还剩 \d/.test(room), `底下写还剩多少（${room}）`);
  await page.keyboard.press("Escape");
});

test("context-detail-return", "关闭上下文详情只退一层，保留展开、滚动位置和焦点", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  await send(t, "你好");
  await idle(t);
  // Enough rows to make the parent scroll on any screen. Only the two
  // snapshot responses are synthetic; the dialogs and their events are real.
  const servers = Array.from({ length: 40 }, (_, i) => ({ name: "source-" + i, tokens: 100, count: 1, detail_id: "item-" + i }));
  let snapshots = 0;
  await page.route("**/api/sessions/*/context", (route) => {
    snapshots++;
    return route.fulfill({ json: { used: 4000, model_window: 200000, categories: [{ key: "mcp_tools", tokens: 4000 }], mcp_servers: servers } });
  });
  await page.route("**/api/sessions/*/context/detail?*", (route) => route.fulfill({ json: { title: "source-30", kind: "tool", content: "fixture" } }));
  await page.getByTestId("context-entry").first().click();
  const panel = page.getByTestId("context-panel");
  const group = panel.getByTestId("context-group-mcpTools");
  await group.click();
  const item = panel.locator(".cb-part.is-detail").filter({ hasText: "source-30" });
  await item.evaluate((el) => el.scrollIntoView({ block: "center", behavior: "instant" }));
  const scroll = () => panel.evaluate((el) => el.scrollTop);
  const top = await scroll();
  t.must(top > 0, "父面板已有滚动偏移");
  for (const close of ["X", "Escape"]) {
    await item.click();
    const dialog = page.locator(".ctx-detail-dialog");
    await dialog.getByText("fixture", { exact: true }).waitFor();
    if (close === "X") await dialog.locator(".el-dialog__headerbtn").click();
    else await page.keyboard.press("Escape");
    await dialog.waitFor({ state: "hidden" });
    t.must(await visible(panel) && await group.getAttribute("aria-expanded") === "true", close + " 关闭详情后仍显示原分组");
    t.check(await scroll() === top && await item.evaluate((el) => el === document.activeElement), "恢复焦点且不跳到顶部");
  }
  t.check(snapshots === 1, "查看详情不重复拉取父面板");
  await page.keyboard.press("Escape");
  await panel.waitFor({ state: "hidden" });
});

// The fuller states of board 26. The trial model's window is 200K and nothing
// here fills it, and the window of a model small enough to fill compacts on
// its own first; so the page is told a smaller window: every answer about a
// conversation passes through this wrapper, which rewrites the window to the
// number kept in localStorage (the way the removed walks/context.cjs did).
// Both fields: the meter divides by working_window when the server sends it
// (cb026098), and by context_window only when it does not; with the default
// working window the two are the same number, so the page sees one window.
function smallerWindow() {
  const real = window.fetch.bind(window);
  window.fetch = async (input, init) => {
    const res = await real(input, init);
    const url = typeof input === "string" ? input : input.url;
    let small = 0;
    try { small = Number(localStorage.getItem("__e2eWindow") || 0); } catch { /* private mode */ }
    if (!small || !/\/api\/sessions\//.test(url) || !res.body) return res;
    const decoder = new TextDecoder(); const encoder = new TextEncoder();
    const body = res.body.pipeThrough(new TransformStream({
      transform(chunk, out) { out.enqueue(encoder.encode(decoder.decode(chunk, { stream: true }).replace(/"(context_window|working_window)":\d+/g, (_, key) => `"${key}":${small}`))); },
    }));
    return new Response(body, { status: res.status, statusText: res.statusText, headers: res.headers });
  };
}

test("context-levels", "上下文快满时：70% 起入口写“上下文 N%”换颜色，90% 起写“快满了 N%”，输入框上方一行给“现在压缩”“开新会话”、键盘按得到；“现在压缩”后对话里留一道线，回车展开摘要", async (t) => {
  const { page, context } = t;
  await context.addInitScript(smallerWindow);
  await openChat(t);
  await freshSession(t);
  // Three exchanges: with one there is nothing to compact ("当前无需压缩").
  for (const text of ["你好", "快答：再说一句", "快答：第三句"]) {
    await send(t, text);
    await idle(t);
  }
  const entry = page.locator("[data-testid=context-entry]").first();
  const state = () => entry.evaluate((el) => {
    const button = el.matches("button") ? el : el.querySelector("button") || el;
    const s = getComputedStyle(button);
    return { text: el.textContent.replace(/\s+/g, " ").trim(), cls: `${el.className} ${button.className}`, color: s.color, label: button.getAttribute("aria-label") || "" };
  });
  const plain = await state();
  // Tokens written the panel's way (walkthrough 23): "9.3k / 200k", as context-breakdown reads them.
  t.check(/^\d+%$/.test(plain.text) && /^上下文用量：已用 \d+%（~?[\d.]+k \/ [\d.]+[kM]）$/.test(plain.label), `入口是一个百分比，读作“上下文用量：已用 N%（用了 / 窗口）”（${plain.text}，${plain.label}）`);
  const used = (/（~?([\d.]+)k \//.exec(plain.label) || [])[1];
  t.must(used, "从入口读出用了多少");
  const at = async (share) => {
    await page.evaluate((w) => localStorage.setItem("__e2eWindow", String(w)), Math.round((Number(used) * 1000) / share));
    await page.reload({ waitUntil: "load" });
    await t.until("页面重新打开", async () => (await composer(page)).isVisible(), 15000);
    await sleep(1500);
    return state();
  };

  t.step("70%");
  const mid = await at(0.76);
  t.check(/^上下文 7\d%$/.test(mid.text) && /\bmid\b/.test(mid.cls) && mid.color !== plain.color, `70% 起入口写“上下文 N%”，换了颜色（${mid.text}）`);
  t.check(!(await visible(page.getByTestId("context-warn"))), "70% 时输入框上方还没有提示行");

  t.step("90%");
  const high = await at(0.93);
  t.check(/^快满了 9\d%$/.test(high.text) && /\bhigh\b/.test(high.cls) && high.color !== mid.color, `90% 起入口写“快满了 N%”，又换了颜色（${high.text}）`);
  const warn = page.getByTestId("context-warn");
  const line = (await warn.innerText().catch(() => "")).replace(/\s+/g, " ").trim();
  t.check(/^上下文快满了，再聊几轮会自动压缩 ?现在压缩 ?开新会话$/.test(line), `输入框上方一行说快满了，给“现在压缩”和“开新会话”（${line || "没有"}）`);
  await (await composer(page)).focus();
  let reached = "";
  for (let i = 0; i < 14 && !/context-warn-(compact|new)/.test(reached); i += 1) {
    await page.keyboard.press("Shift+Tab");
    reached = await page.evaluate(() => document.activeElement?.getAttribute("data-testid") || "");
  }
  t.check(/context-warn-(compact|new)/.test(reached), "从输入框按 Shift+Tab 能到这一行的按钮");

  t.step("现在压缩");
  await page.getByTestId("context-warn-compact").click();
  const rule = page.getByTestId("compaction-rule").last();
  const ruled = await t.until("压缩完的分隔线", () => visible(rule), 30000).then(() => true, () => false);
  t.check(ruled && /之前的 \d+ 条消息已压缩成摘要/.test(await rule.innerText().catch(() => "")), "压缩完，对话里留一道线：“之前的 N 条消息已压缩成摘要”");
  if (ruled) {
    const toggle = rule.getByTestId("compaction-summary-toggle");
    await toggle.focus();
    await page.keyboard.press("Enter");
    await t.until("摘要展开", async () => (await toggle.getAttribute("aria-expanded")) === "true", 3000).catch(() => {});
    t.check((await toggle.getAttribute("aria-expanded")) === "true" && /收起摘要/.test(await toggle.innerText()), "在“查看摘要”上按回车，摘要就地展开，按钮变成“收起摘要”");
  }
  await page.evaluate(() => localStorage.removeItem("__e2eWindow")).catch(() => {});
}, { timeout: 90000 });

test("csv-lenient", "两段含逗号的 CSV 回答显示为表格，保留末列原话并拼回千分位数字（用户反馈 r67：csv 表格显示成原文）", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  await send(t, "演示 csv 表格");
  await idle(t);
  const main = L.main(page);
  const tables = main.locator(".data-table table");
  await t.until("两张 CSV 表格画出来", async () => (await tables.count()) === 2, 10000);
  t.check(!/表格格式不正确/.test(await mainText(page)), "回答里没有“表格格式不正确”的提示");
  t.check((await main.locator(".data-table-fallback").count()) === 0, "回答里没有退回原文的表格块");
  t.check((await tables.count()) === 2, "两段 CSV 都显示为表格");
  const first = tables.nth(0);
  t.check((await first.locator("thead th").count()) === 4, "第一张表保留四列表头");
  const reason = await first.locator("tbody tr").nth(0).locator("td").last().innerText();
  t.check(reason.includes('并抢"最早进入新千年"'), "第一行末格保留逗号后的话和原有引号");
  const second = tables.nth(1);
  t.check((await second.locator("thead th").count()) === 3, "第二张表保留三列表头");
  const input = await second.locator("tbody tr").nth(1).locator("td").first().innerText();
  t.check(input === "随机 n=1,000,000", "第二张表第二行的千分位数字拼回第一格");
}, { timeout: 60000 });

module.exports = cases;
