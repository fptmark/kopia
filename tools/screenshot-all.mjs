// Screenshots a list of UI paths with headless Chrome over the DevTools protocol. The login is read from
// ~/.config/kopia-server/credentials and sent as a header; no URL with a login in it is built or printed.
// usage: node screenshot-all.mjs <port> <outDir> <path>...   (a path may be name=/path)
import fs from "node:fs";
import os from "node:os";

const [, , port, outDir, ...paths] = process.argv;
const creds = fs.readFileSync(os.homedir() + "/.config/kopia-server/credentials", "utf8");
const pw = /^password:?\s+(.+)$/m.exec(creds)[1].trim();
const auth = "Basic " + Buffer.from("kopia:" + pw).toString("base64");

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
await send("Network.enable");
await send("Network.setExtraHTTPHeaders", { headers: { Authorization: auth } });
await send("Page.enable");
await send("Emulation.setDeviceMetricsOverride", { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false });
fs.mkdirSync(outDir, { recursive: true });
for (const spec of paths) {
  const at = spec.indexOf("=");
  const [name, p] = at > 0 && spec[0] !== "/" ? [spec.slice(0, at), spec.slice(at + 1)] : [spec.replace(/[^a-z0-9]+/gi, "_"), spec];
  await send("Page.navigate", { url: `http://127.0.0.1:51515${p}` });
  await sleep(4500);
  const h = (await send("Runtime.evaluate", { expression: "Math.min(document.documentElement.scrollHeight, 2400)", returnByValue: true })).result.value;
  await send("Emulation.setDeviceMetricsOverride", { width: 1440, height: h, deviceScaleFactor: 1, mobile: false });
  const shot = await send("Page.captureScreenshot", { format: "png" });
  fs.writeFileSync(`${outDir}/${name}.png`, Buffer.from(shot.data, "base64"));
  console.log("saved", name);
}
ws.close();
await fetch(`http://127.0.0.1:${port}/json/close/${target.id}`);
process.exit(0);
