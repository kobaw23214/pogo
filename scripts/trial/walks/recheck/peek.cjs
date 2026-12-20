// Prints the ARIA snapshot of a page (or a region) to learn its names before writing a look:
//   node peek.cjs home|login|<path or url> [css scope] [wait ms]   (ACC=alice by default)
const { open, sleep, finish } = require("./kit.cjs");
(async () => {
  const [url, scope, extra] = process.argv.slice(2);
  const t = await open("peek", { noToken: url === "login", account: process.env.ACC });
  if (url && url !== "login" && url !== "home") { await t.page.goto(url.startsWith("http") ? url : t.inst.app + url, { waitUntil: "load" }); }
  await sleep(Number(extra || 1500));
  const loc = scope ? t.page.locator(scope).first() : t.page.locator("body");
  console.log(await loc.ariaSnapshot({ timeout: 5000 }).catch((e) => String(e)));
  await t.page.screenshot({ path: require("path").join(require("./kit.cjs").OUT, "peek.png") });
  await t.done(); await finish("peek.json");
})();
