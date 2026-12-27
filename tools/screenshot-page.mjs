// Opens a URL in headless Chrome (DevTools protocol), waits, optionally runs JS, and saves a screenshot.
import fs from "node:fs";

const [, , port, url, out, width, height, waitMs, extraJs] = process.argv;
const target = await (await fetch(`http://127.0.0.1:${port}/json/new?about:blank`, { method: "PUT" })).json();
const ws = new WebSocket(target.webSocketDebuggerUrl);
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
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
await send("Page.enable");
await send("Emulation.setDeviceMetricsOverride", { width: +width, height: +height, deviceScaleFactor: 1, mobile: false });
await send("Page.navigate", { url });
await sleep(+waitMs || 3000);
if (extraJs) {
  const r = await send("Runtime.evaluate", { expression: extraJs, awaitPromise: true, returnByValue: true });
  if (r?.exceptionDetails) console.error("js error:", JSON.stringify(r.exceptionDetails).slice(0, 300));
  await sleep(1500);
}
const shot = await send("Page.captureScreenshot", { format: "png" });
fs.writeFileSync(out, Buffer.from(shot.data, "base64"));
ws.close();
