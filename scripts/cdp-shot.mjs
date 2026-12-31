// Capture the running WebView2 (or any CDP page) without extra npm packages.
// Usage: node scripts/cdp-shot.mjs <debug-port> <output.png> [page-url-prefix]
// Node 22 provides the global WebSocket used here.
import fs from "node:fs";
import path from "node:path";

const port = Number(process.argv[2] || 9222);
const outFile = process.argv[3] || "frontend/screenshots/desktop.png";
const urlPrefix = process.argv[4] || "";

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

async function getTarget() {
  for (let attempt = 0; attempt < 80; attempt++) {
    try {
      const res = await fetch(`http://127.0.0.1:${port}/json`);
      const targets = await res.json();
      const pages = targets.filter((t) => t.type === "page" && t.webSocketDebuggerUrl);
      const target = pages.find((t) => !urlPrefix || t.url.includes(urlPrefix));
      if (target) return target;
    } catch {
      // DevTools endpoint may not be listening yet.
    }
    await sleep(250);
  }
  throw new Error(`No CDP page found on port ${port}`);
}

const target = await getTarget();
const ws = new WebSocket(target.webSocketDebuggerUrl);
const pending = new Map();
const errors = [];
let seq = 0;

ws.onmessage = (message) => {
  const payload = JSON.parse(String(message.data));
  if (payload.id && pending.has(payload.id)) {
    const { resolve, reject } = pending.get(payload.id);
    pending.delete(payload.id);
    if (payload.error) reject(new Error(JSON.stringify(payload.error)));
    else resolve(payload.result);
    return;
  }
  if (payload.method === "Runtime.exceptionThrown") {
    errors.push({ type: "exception", text: payload.params?.exceptionDetails?.text || "unknown" });
  }
  if (payload.method === "Runtime.consoleAPICalled" && payload.params?.type === "error") {
    errors.push({
      type: "console.error",
      text: (payload.params.args || []).map((a) => a.value ?? a.description ?? "").join(" "),
    });
  }
  if (payload.method === "Log.entryAdded" && payload.params?.entry?.level === "error") {
    const entry = payload.params.entry;
    // Wails v3 desktop intentionally returns 404 for this optional server-mode
    // hook (application.go: "Return 404 so the runtime's loadOptionalScript
    // skips it"), so it is not an application error.
    if (!String(entry.url || "").endsWith("/wails/custom.js")) {
      errors.push({ type: "log", text: entry.text || "unknown", url: entry.url });
    }
  }
};

await new Promise((resolve, reject) => {
  ws.onopen = resolve;
  ws.onerror = () => reject(new Error("CDP WebSocket failed to open"));
});

function send(method, params = {}) {
  return new Promise((resolve, reject) => {
    const id = ++seq;
    pending.set(id, { resolve, reject });
    ws.send(JSON.stringify({ id, method, params }));
  });
}

await send("Runtime.enable");
await send("Log.enable");
await send("Page.enable");

for (let attempt = 0; attempt < 80; attempt++) {
  const result = await send("Runtime.evaluate", {
    expression: `JSON.stringify({state: document.readyState, text: document.body?.innerText?.slice(0, 4000) || ""})`,
    returnByValue: true,
  });
  try {
    const state = JSON.parse(result.result.value || "{}");
    if (state.state === "complete" && state.text.length > 40) break;
  } catch {
    // Page may be navigating; try again.
  }
  await sleep(250);
}
await sleep(1200);

const metricsResult = await send("Runtime.evaluate", {
  expression: `JSON.stringify({
    title: document.title,
    url: location.href,
    width: innerWidth,
    height: innerHeight,
    scrollWidth: document.documentElement.scrollWidth,
    scrollHeight: document.documentElement.scrollHeight,
    rootChildren: document.getElementById("root")?.children?.length || 0,
    text: (document.body?.innerText || "").slice(0, 3000),
    buttons: [...document.querySelectorAll("button")].slice(0, 40).map((b) => (b.innerText || b.getAttribute("aria-label") || "").trim()),
  })`,
  returnByValue: true,
});
const metrics = JSON.parse(metricsResult.result.value || "{}");
if (process.env.YOUYOU_CDP_ACTION) {
  const actionResult = await send("Runtime.evaluate", {
    expression: process.env.YOUYOU_CDP_ACTION,
    awaitPromise: true,
    returnByValue: true,
  });
  metrics.actionResult = actionResult.result?.value ?? actionResult.exceptionDetails?.text ?? null;
  await sleep(Number(process.env.YOUYOU_CDP_AFTER_ACTION_MS || 1500));
}

const shot = await send("Page.captureScreenshot", { format: "png", captureBeyondViewport: false });
fs.mkdirSync(path.dirname(path.resolve(outFile)), { recursive: true });
fs.writeFileSync(outFile, Buffer.from(shot.data, "base64"));
console.log(JSON.stringify({ targetUrl: target.url, screenshot: outFile, metrics, errors }, null, 2));
ws.close();
process.exit(errors.some((e) => e.type === "exception" || e.type === "console.error") ? 2 : 0);
