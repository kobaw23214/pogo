// What the first screen and the conversation page actually transfer.
// Usage: node perf.cjs <port-base> <workdir> [--out file.json]
// Note: with up.sh the front end is served by vite preview, which does not compress;
// to measure the embedded, compressed build, point <port-base> at an instance started without -web-dev.
const fs = require("fs");
const lib = require("./lib.cjs");

const args = lib.parseArgs(process.argv.slice(2), { flags: [] });
const [base, work] = args._;
if (!base || !work) { console.error("usage: node perf.cjs <port-base> <workdir> [--out file.json]"); process.exit(1); }

(async () => {
  const inst = lib.instance(base, work);
  const { chromium } = lib.findPlaywright();
  const browser = await chromium.launch();
  try {
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: "zh-CN" });
    const page = await context.newPage();
    const client = await context.newCDPSession(page);
    await client.send("Network.enable");
    let bytes = 0; let requests = 0; const byType = {};
    const types = new Map();
    client.on("Network.responseReceived", (e) => { types.set(e.requestId, e.type); });
    client.on("Network.loadingFinished", (e) => {
      const type = types.get(e.requestId) || "Other";
      if (type === "EventSource" || type === "WebSocket") return;
      bytes += e.encodedDataLength; requests += 1; byType[type] = (byType[type] || 0) + e.encodedDataLength;
    });
    const snapshot = async () => ({ requests, transferredBytes: Math.round(bytes), byType: { ...byType }, domNodes: await page.evaluate(() => document.querySelectorAll("*").length) });

    await page.goto(`${inst.app}/manage?token=${inst.token}`, { waitUntil: "load" });
    await page.waitForTimeout(3000);
    const first = await snapshot();
    await page.goto(inst.chat, { waitUntil: "load" });
    await page.waitForTimeout(3500);
    const after = await snapshot();
    const result = {
      at: new Date().toISOString(),
      firstScreen: first,
      conversationPage: { requests: after.requests - first.requests, transferredBytes: after.transferredBytes - first.transferredBytes, domNodes: after.domNodes },
    };
    if (args.out) fs.writeFileSync(args.out, JSON.stringify(result, null, 1));
    console.log(JSON.stringify(result, null, 1));
    console.log(`summary: first screen ${(first.transferredBytes / 1024).toFixed(0)} KB in ${first.requests} requests; conversation page +${((after.transferredBytes - first.transferredBytes) / 1024).toFixed(0)} KB, ${after.domNodes} DOM nodes`);
  } finally { await browser.close(); }
})().catch((error) => { console.error(String(error).split("\n")[0]); process.exit(1); });
