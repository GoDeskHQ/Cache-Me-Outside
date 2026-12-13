// Electron main process: hardened windows, the IPC bridge, profile storage,
// the control plane console window, and Studio connections.
import { app, BrowserWindow, ipcMain, session, shell, type WebContents } from "electron";
import * as path from "node:path";
import { checkControlURL } from "../shared/profile.js";
import { CHANNELS, hardenedPrefs, RENDERER_CSP, type Channel } from "../shared/security.js";
import * as store from "./store.js";
import * as studio from "./studio.js";

const RENDERER = path.join(__dirname, "..", "..", "renderer", "index.html");
const ICON = path.join(__dirname, "..", "..", "..", "build", "icon.png");

let mainWin: BrowserWindow | null = null;
const trusted = new Set<number>(); // webContents ids allowed to use the bridge

function safeExternal(url: string) {
  try {
    if (new URL(url).protocol === "https:") void shell.openExternal(url);
  } catch {
    /* ignore */
  }
}

function lockDown(wc: WebContents, allowedOrigin: string | null) {
  wc.setWindowOpenHandler(({ url }) => {
    safeExternal(url);
    return { action: "deny" };
  });
  wc.on("will-navigate", (e, url) => {
    let origin = "";
    try {
      origin = new URL(url).origin;
    } catch {
      /* invalid */
    }
    if (!allowedOrigin || origin !== allowedOrigin) {
      e.preventDefault();
      safeExternal(url);
    }
  });
  wc.on("will-attach-webview", (e) => e.preventDefault());
}

function createMain() {
  mainWin = new BrowserWindow({
    width: 1280,
    height: 820,
    minWidth: 960,
    minHeight: 600,
    title: "Cache Me Outside",
    icon: ICON,
    backgroundColor: "#0b1020",
    show: false,
    webPreferences: hardenedPrefs(path.join(__dirname, "..", "preload", "preload.js")),
  });
  trusted.add(mainWin.webContents.id);
  lockDown(mainWin.webContents, null);
  mainWin.once("ready-to-show", () => mainWin?.show());
  mainWin.on("closed", () => {
    mainWin = null;
  });
  void mainWin.loadFile(RENDERER);
}

/** Control Plane Mode: the cmod web console in its own partition, no preload. */
function openControl(profileId: string) {
  const p = store.getProfile(profileId);
  if (p.kind !== "control") throw new Error("not a control plane profile");
  const origin = checkControlURL(p.url);
  const partition = "persist:cp-" + p.id;
  const ses = session.fromPartition(partition);
  ses.setPermissionRequestHandler((_wc, _perm, cb) => cb(false));
  const token = store.getSecret(p.id);
  ses.webRequest.onBeforeSendHeaders({ urls: [origin + "/api/*"] }, (d, cb) => {
    const headers = { ...d.requestHeaders };
    if (token && !headers["Authorization"]) headers["Authorization"] = "Bearer " + token;
    cb({ requestHeaders: headers });
  });
  const win = new BrowserWindow({
    width: 1280,
    height: 860,
    title: p.name + " - Cache Me Outside",
    icon: ICON,
    webPreferences: hardenedPrefs(undefined, partition),
  });
  lockDown(win.webContents, origin);
  void win.loadURL(origin + "/app");
}

type Handler = (...args: unknown[]) => unknown;

const handlers: Record<Channel, Handler> = {
  "profiles:list": () => store.listProfiles(),
  "profiles:save": (p) => store.saveProfile(p),
  "profiles:delete": (id) => store.deleteProfile(String(id)),
  "profiles:setSecret": (id, secret) => {
    if (typeof secret !== "string" || secret.length > 4096) throw new Error("invalid secret");
    store.getProfile(String(id));
    store.setSecret(String(id), secret);
  },
  "profiles:hasSecret": (id) => store.hasSecret(String(id)),
  "secure:available": () => store.secureAvailable(),
  "control:open": (id) => openControl(String(id)),
  "studio:connect": (id) => studio.connect(id),
  "studio:disconnect": (id) => studio.disconnect(id),
  "studio:command": (id, argv, confirmed) => studio.command(id, argv, confirmed),
  "studio:scan": (id, cursor, pattern, count) => studio.scan(id, cursor, pattern, count),
  "studio:inspect": (id, key) => studio.inspect(id, key),
  "studio:setString": (id, key, value) => studio.setString(id, key, value),
  "studio:setHashField": (id, key, field, value) => studio.setHashField(id, key, field, value),
  "studio:setTTL": (id, key, s) => studio.setTTL(id, key, s),
  "studio:delete": (id, key, confirm) => studio.del(id, key, confirm),
  "studio:info": (id) => studio.info(id),
  "studio:slowlog": (id, n) => studio.slowlog(id, n),
};

function registerIPC() {
  for (const ch of CHANNELS) {
    ipcMain.handle(ch, async (event, ...args) => {
      if (!trusted.has(event.sender.id) || !event.senderFrame || !event.senderFrame.url.startsWith("file://")) {
        throw new Error("untrusted sender");
      }
      return handlers[ch](...args);
    });
  }
}

app.enableSandbox();
app.on("web-contents-created", (_e, wc) => {
  wc.on("will-attach-webview", (ev) => ev.preventDefault());
});

void app.whenReady().then(() => {
  session.defaultSession.setPermissionRequestHandler((_wc, _perm, cb) => cb(false));
  session.defaultSession.webRequest.onHeadersReceived((d, cb) => {
    if (d.url.startsWith("file://")) {
      cb({ responseHeaders: { ...d.responseHeaders, "Content-Security-Policy": [RENDERER_CSP] } });
      return;
    }
    cb({});
  });
  registerIPC();
  createMain();
  app.on("activate", () => {
    if (BrowserWindow.getAllWindows().length === 0) createMain();
  });
});

app.on("window-all-closed", () => {
  studio.disconnectAll();
  if (process.platform !== "darwin") app.quit();
});
