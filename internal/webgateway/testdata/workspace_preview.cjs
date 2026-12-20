const assert = require("node:assert/strict");
const { findPlaywright } = require("../../../scripts/trial/lib.cjs");
const [, , url, control] = process.argv;
(async () => {
  const browser = await findPlaywright().chromium.launch();
  try {
    const context = await browser.newContext();
    const page = await context.newPage();
    await context.addCookies([{ name: "pi_session", value: "fixture", url, sameSite: "Strict", httpOnly: true }]);
    const log = [];
    page.on("console", e => { if(e.type()==="error") log.push(e.text()); });
    page.on("pageerror", e => log.push(String(e)));
    try {
      await page.goto(url);
      const frame = () => page.frameLocator('iframe');
      const waitFor = async (fn) => { const deadline = Date.now()+12000; do { if(await fn().catch(()=>false))return; await new Promise(r=>setTimeout(r,75)); } while(Date.now()<deadline); throw Error("Timed out: "+ await frame().locator("body").innerText({timeout:1000}).catch(()=>"unavailable")); };
      await waitFor(async () => await frame().locator("#out").textContent({timeout:300}) === "fetched");
      assert.equal(await frame().locator("h1").evaluate(el=>getComputedStyle(el).color),"rgb(11, 22, 33)");
      await waitFor(async()=>await frame().locator("body").getAttribute("data-xhr",{timeout:300})==="fetched");
      await waitFor(async()=>await frame().locator("body").getAttribute("data-sse",{timeout:300})==="private event");
      await waitFor(async()=>await frame().locator("body").getAttribute("data-ws",{timeout:300})==="demo:private socket");
      assert.equal(await frame().locator("#logo").evaluate(el=>el.naturalWidth),20);
      assert.equal(await frame().locator("body").evaluate(()=>{try{return !!parent.document}catch{return false}}),false);
      await frame().locator("button").click();
      await waitFor(async()=>await frame().locator("p").textContent({timeout:300})==="posted ok");
      const outsider=await browser.newContext(), strangers=await outsider.newPage();
      assert.equal((await strangers.goto(url)).status(),404);
      await outsider.close();
      await fetch(control+"/control/swap");
      await waitFor(async()=>await frame().locator("h1").textContent({timeout:300})==="two");
      assert.equal(page.url(),url);
      await waitFor(async()=>await frame().locator("body").getAttribute("data-ws",{timeout:300})==="demo:private socket");
      await waitFor(async()=>await frame().locator("body").getAttribute("data-sse",{timeout:300})==="private event");
      assert.equal(await (await fetch(control+"/control/connections")).text(),"1 1");
      await fetch(control+"/control/revoke");
      await waitFor(async()=>await page.locator("iframe").count()===0);
      await waitFor(async()=>await (await fetch(control+"/control/connections")).text()==="0 0");
      console.log("PASS authenticated document, ES-module import, stylesheet, image, JSON fetch and XHR, form POST, EventSource, WebSocket, live connection closure, forwarded URL denial, same URL switched, revoked view removed");
    } catch(error){throw Error(String(error)+"\n"+log.join("\n"))}
  } finally { await browser.close(); }
})().catch(error=>{console.error(error);process.exitCode=1});
