// The only bridge between the renderer and the main process. It exposes named
// functions over a fixed channel list; no Node APIs, ipcRenderer or events.
import { contextBridge, ipcRenderer } from "electron";

const call =
  (ch: string) =>
  (...args: unknown[]) =>
    ipcRenderer.invoke(ch, ...args);

const api = Object.freeze({
  profiles: Object.freeze({
    list: call("profiles:list"),
    save: call("profiles:save"),
    remove: call("profiles:delete"),
    setSecret: call("profiles:setSecret"),
    hasSecret: call("profiles:hasSecret"),
  }),
  secureAvailable: call("secure:available"),
  openControl: call("control:open"),
  studio: Object.freeze({
    connect: call("studio:connect"),
    disconnect: call("studio:disconnect"),
    command: call("studio:command"),
    scan: call("studio:scan"),
    inspect: call("studio:inspect"),
    setString: call("studio:setString"),
    setHashField: call("studio:setHashField"),
    setTTL: call("studio:setTTL"),
    remove: call("studio:delete"),
    info: call("studio:info"),
    slowlog: call("studio:slowlog"),
  }),
});

contextBridge.exposeInMainWorld("cmo", api);
