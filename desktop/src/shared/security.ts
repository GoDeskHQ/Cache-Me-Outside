// Security settings shared by the main process and the tests.

export const RENDERER_CSP = [
  "default-src 'none'",
  "script-src 'self'",
  "style-src 'self'",
  "img-src 'self' data:",
  "font-src 'self'",
  "connect-src 'none'",
  "object-src 'none'",
  "base-uri 'none'",
  "form-action 'none'",
  "frame-ancestors 'none'",
].join("; ");

/** webPreferences for every window; the console window gets no preload. */
export function hardenedPrefs(preload?: string, partition?: string) {
  return {
    contextIsolation: true,
    nodeIntegration: false,
    nodeIntegrationInWorker: false,
    nodeIntegrationInSubFrames: false,
    sandbox: true,
    webSecurity: true,
    allowRunningInsecureContent: false,
    experimentalFeatures: false,
    webviewTag: false,
    spellcheck: false,
    navigateOnDragDrop: false,
    ...(preload ? { preload } : {}),
    ...(partition ? { partition } : {}),
  } as const;
}

/** IPC channels the preload bridge exposes; nothing else is reachable. */
export const CHANNELS = [
  "profiles:list",
  "profiles:save",
  "profiles:delete",
  "profiles:setSecret",
  "profiles:hasSecret",
  "secure:available",
  "control:open",
  "studio:connect",
  "studio:disconnect",
  "studio:command",
  "studio:scan",
  "studio:inspect",
  "studio:setString",
  "studio:setHashField",
  "studio:setTTL",
  "studio:delete",
  "studio:info",
  "studio:slowlog",
] as const;
export type Channel = (typeof CHANNELS)[number];
