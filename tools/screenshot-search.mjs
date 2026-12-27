// Drives headless Chrome over the DevTools protocol: opens the search page, runs a search, takes a screenshot.
import fs from "node:fs";

const [, , port, url, pattern, out, width, height, extraJs] = process.argv;
const targets = await (await fetch(`http://127.0.0.1:${port}/json/new?about:blank`, { method: "PUT" })).json();
const ws = new WebSocket(targets.webSocketDebuggerUrl);
await new Promise((r) => (ws.onopen = r));

let id = 0;
const pending = new Map();
ws.onmessage = (m) => {
  const d = JSON.parse(m.data);
  if (d.id && pending.has(d.id)) {
    pending.get(d.id)(d.result);
    pending.delete(d.id);
  }
};
const send = (method, params = {}) => new Promise((r) => { const i = ++id; pending.set(i, r); ws.send(JSON.stringify({ id: i, method, params })); });
const evalJs = async (expression) => (await send("Runtime.evaluate", { expression, awaitPromise: true, returnByValue: true })).result?.value;
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

await send("Page.enable");
await send("Emulation.setDeviceMetricsOverride", { width: +width, height: +height, deviceScaleFactor: 1, mobile: false });
await send("Page.navigate", { url });
await sleep(3000);

await evalJs(`(() => {
  const el = document.querySelector('[data-testid="search-pattern"]');
  const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set;
  set.call(el, ${JSON.stringify(pattern)});
  el.dispatchEvent(new Event('input', { bubbles: true }));
})()`);
await sleep(300);
if (extraJs) await evalJs(extraJs);
await sleep(300);
await evalJs(`document.querySelector('[data-testid="start-search"]').click()`);

for (let i = 0; i < 60; i++) {
  await sleep(500);
  const done = await evalJs(`!document.querySelector('[data-testid="cancel-search"]') && (!!document.querySelector('[data-testid="search-results"]') || !!document.querySelector('[data-testid="no-results"]'))`);
  if (done) break;
}
await sleep(500);
const shot = await send("Page.captureScreenshot", { format: "png" });
fs.writeFileSync(out, Buffer.from(shot.data, "base64"));
ws.close();
