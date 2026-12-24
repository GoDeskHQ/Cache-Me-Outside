import type { Profile } from "../shared/profile";
import { needsConfirm, tokenize } from "../shared/tokenize";
import { bytes, clear, errText, h, ttlText } from "./dom";

const app = document.getElementById("app") as HTMLElement;
const api = window.cmo;

type State = { profiles: Profile[]; conn: { id: string; profile: Profile } | null; tab: string };
const state: State = { profiles: [], conn: null, tab: "keys" };

function toast(msg: string, kind: "ok" | "err" = "ok") {
  const t = h("div", { class: "toast " + kind, role: "status" }, msg);
  document.body.append(t);
  setTimeout(() => t.remove(), 4000);
}

function newId(): string {
  return crypto.randomUUID();
}

async function refresh() {
  state.profiles = await api.profiles.list();
  render();
}

function render() {
  clear(
    app,
    h("aside", { class: "side" },
      h("div", { class: "brand" }, h("img", { src: "./logo.png", alt: "", width: "28", height: "28" }), h("span", {}, "Cache Me Outside")),
      h("button", { class: "btn primary", onclick: () => editProfile(null) }, "New profile"),
      h("nav", { class: "plist", "aria-label": "Server profiles" }, ...state.profiles.map(profileRow)),
    ),
    h("main", { class: "main" }, state.conn ? studioView() : welcome()),
  );
}

function profileRow(p: Profile): HTMLElement {
  const active = state.conn?.profile.id === p.id;
  return h("div", { class: "prow" + (active ? " active" : "") },
    h("div", { class: "pname" }, p.name),
    h("div", { class: "pmeta" }, p.kind === "control" ? "Control plane · " + new URL(p.url).host : "Direct · " + p.host + ":" + p.port + (p.tls ? " · TLS" : "")),
    h("div", { class: "pactions" },
      p.kind === "control"
        ? h("button", { class: "btn", onclick: () => api.openControl(p.id).catch((e) => toast(errText(e), "err")) }, "Open console")
        : h("button", { class: "btn", onclick: () => connect(p) }, active ? "Connected" : "Connect"),
      h("button", { class: "btn ghost", onclick: () => editProfile(p) }, "Edit"),
    ),
  );
}

function welcome(): HTMLElement {
  return h("section", { class: "welcome" },
    h("h1", {}, "Welcome"),
    h("p", {}, "Add a control plane profile to open your Cache Me Outside console, or a direct profile to browse any RESP-compatible server in Studio."),
  );
}

async function editProfile(p: Profile | null) {
  const secure = await api.secureAvailable();
  const kind = h("select", { name: "kind" }, h("option", { value: "control" }, "Control plane"), h("option", { value: "direct" }, "Direct instance (Studio)")) as HTMLSelectElement;
  kind.value = p?.kind ?? "control";
  const f = (name: string, label: string, value = "", type = "text") =>
    h("label", { class: "field", "data-f": name }, h("span", {}, label), h("input", { name, value, type, autocomplete: "off" }));
  const form = h("form", { class: "dialog-body" },
    h("label", { class: "field" }, h("span", {}, "Type"), kind),
    f("name", "Name", p?.name ?? ""),
    f("url", "Server URL", p?.kind === "control" ? p.url : "https://"),
    f("host", "Host", p?.kind === "direct" ? p.host : "127.0.0.1"),
    f("port", "Port", p?.kind === "direct" ? String(p.port) : "6379", "number"),
    f("username", "Username (ACL)", p?.kind === "direct" ? p.username : ""),
    f("servername", "TLS server name (optional)", p?.kind === "direct" ? p.servername ?? "" : ""),
    h("label", { class: "check", "data-f": "tls" }, h("input", { type: "checkbox", name: "tls", ...(p?.kind === "direct" && p.tls ? { checked: true } : {}) }), "Use TLS"),
    h("label", { class: "check", "data-f": "plain" }, h("input", { type: "checkbox", name: "allowPlaintext" }), "Allow plaintext to a non-local server"),
    f("secret", p?.kind === "direct" ? "Password (leave blank to keep)" : "API token (leave blank to keep)", "", "password"),
    secure ? null : h("p", { class: "warn" }, "OS encryption is unavailable; secrets are kept only for this session."),
    h("p", { class: "err", role: "alert" }),
  ) as HTMLFormElement;
  const sync = () => {
    const ctl = kind.value === "control";
    form.querySelectorAll<HTMLElement>("[data-f]").forEach((el) => {
      const n = el.dataset.f as string;
      el.hidden = ctl ? !["name", "url", "secret"].includes(n) : n === "url";
    });
  };
  kind.addEventListener("change", sync);
  sync();
  const dlg = h("dialog", { class: "dialog", "aria-label": "Server profile" },
    h("h2", {}, p ? "Edit profile" : "New profile"),
    form,
    h("div", { class: "dialog-actions" },
      p ? h("button", { class: "btn danger ghost", onclick: () => removeProfile(p, dlg as HTMLDialogElement) }, "Delete profile") : null,
      h("span", { class: "spacer" }),
      h("button", { class: "btn ghost", onclick: () => (dlg as HTMLDialogElement).close() }, "Cancel"),
      h("button", { class: "btn primary", onclick: save }, "Save"),
    ),
  ) as HTMLDialogElement;
  async function save() {
    const d = new FormData(form);
    const g = (k: string) => String(d.get(k) ?? "");
    const draft = { id: p?.id ?? newId(), kind: kind.value, name: g("name"), url: g("url"), host: g("host"), port: Number(g("port")), username: g("username"), servername: g("servername"), tls: d.get("tls") === "on", allowPlaintext: d.get("allowPlaintext") === "on" };
    try {
      const saved = await api.profiles.save(draft);
      if (g("secret")) await api.profiles.setSecret(saved.id, g("secret"));
      dlg.close();
      toast("Profile saved");
      await refresh();
    } catch (e) {
      (form.querySelector(".err") as HTMLElement).textContent = errText(e);
    }
  }
  dlg.addEventListener("close", () => dlg.remove());
  document.body.append(dlg);
  dlg.showModal();
}

async function removeProfile(p: Profile, dlg: HTMLDialogElement) {
  if (!window.confirm("Delete the profile " + p.name + " and its stored secret?")) return;
  await api.profiles.remove(p.id);
  dlg.close();
  if (state.conn?.profile.id === p.id) state.conn = null;
  await refresh();
}

async function connect(p: Profile) {
  if (state.conn) await api.studio.disconnect(state.conn.id).catch(() => undefined);
  try {
    const c = await api.studio.connect(p.id);
    state.conn = { id: c.id, profile: p };
    state.tab = "keys";
    render();
  } catch (e) {
    state.conn = null;
    toast("Connection failed: " + errText(e), "err");
    render();
  }
}

function studioView(): HTMLElement {
  const conn = state.conn!;
  const body = h("div", { class: "tabbody" });
  const tabs = ["keys", "console", "info", "slowlog"];
  const labels: Record<string, string> = { keys: "Keys", console: "Console", info: "Server info", slowlog: "Slowlog" };
  const bar = h("div", { class: "tabs", role: "tablist" }, ...tabs.map((t) =>
    h("button", { role: "tab", "aria-selected": String(state.tab === t), class: "tab", onclick: () => { state.tab = t; render(); } }, labels[t])));
  const views: Record<string, (el: HTMLElement) => void> = { keys: keysView, console: consoleView, info: infoView, slowlog: slowlogView };
  views[state.tab](body);
  return h("section", { class: "studio" },
    h("header", { class: "shead" },
      h("h1", {}, conn.profile.name),
      h("button", { class: "btn ghost", onclick: async () => { await api.studio.disconnect(conn.id); state.conn = null; render(); } }, "Disconnect")),
    bar, body);
}

function keysView(el: HTMLElement) {
  const id = state.conn!.id;
  const pattern = h("input", { placeholder: "Pattern, e.g. user:*", value: "*", "aria-label": "Key pattern" }) as HTMLInputElement;
  const list = h("ul", { class: "keys", "aria-label": "Keys" });
  const detail = h("div", { class: "detail" }, h("p", { class: "muted" }, "Select a key"));
  const more = h("button", { class: "btn ghost", hidden: true }, "Load more") as HTMLButtonElement;
  let cursor = "0";
  async function load(reset: boolean) {
    if (reset) {
      cursor = "0";
      list.replaceChildren();
    }
    try {
      const r = await api.studio.scan(id, cursor, pattern.value || "*", 500);
      cursor = r.cursor;
      for (const k of r.keys) list.append(h("li", {}, h("button", { class: "krow", onclick: () => show(k.key) }, h("span", { class: "ktype t-" + k.type }, k.type), h("span", { class: "kname" }, k.key))));
      more.hidden = cursor === "0";
    } catch (e) {
      toast(errText(e), "err");
    }
  }
  async function show(key: string) {
    try {
      const v = await api.studio.inspect(id, key);
      const val = h("pre", { class: "value" }, typeof v.value === "string" ? v.value : JSON.stringify(v.value, null, 2));
      const ttl = h("input", { type: "number", value: v.ttlMs > 0 ? String(Math.round(v.ttlMs / 1000)) : "", placeholder: "seconds", "aria-label": "TTL seconds" }) as HTMLInputElement;
      const editor = v.type === "string" ? (h("textarea", { class: "edit", "aria-label": "Value" }) as HTMLTextAreaElement) : null;
      if (editor) editor.value = String(v.value ?? "");
      const hf = v.type === "hash" ? h("div", { class: "row" }, h("input", { placeholder: "field", name: "hf" }), h("input", { placeholder: "value", name: "hv" }),
        h("button", { class: "btn", onclick: async () => {
          const f = (hf!.querySelector("[name=hf]") as HTMLInputElement).value;
          const val2 = (hf!.querySelector("[name=hv]") as HTMLInputElement).value;
          try { await api.studio.setHashField(id, key, f, val2); toast("Field saved"); show(key); } catch (e) { toast(errText(e), "err"); }
        } }, "Set field")) : null;
      clear(detail,
        h("div", { class: "dhead" }, h("h2", {}, key), h("span", { class: "ktype t-" + v.type }, v.type)),
        h("dl", { class: "meta" }, h("dt", {}, "TTL"), h("dd", {}, ttlText(v.ttlMs)), h("dt", {}, "Length"), h("dd", {}, v.length === null ? "-" : String(v.length))),
        editor ?? val,
        editor ? h("button", { class: "btn primary", onclick: async () => { try { await api.studio.setString(id, key, editor.value); toast("Saved"); } catch (e) { toast(errText(e), "err"); } } }, "Save value") : null,
        hf,
        h("div", { class: "row" }, ttl,
          h("button", { class: "btn", onclick: async () => { try { await api.studio.setTTL(id, key, Number(ttl.value)); toast("TTL updated"); show(key); } catch (e) { toast(errText(e), "err"); } } }, "Set TTL"),
          h("button", { class: "btn ghost", onclick: async () => { try { await api.studio.setTTL(id, key, -1); toast("Expiry removed"); show(key); } catch (e) { toast(errText(e), "err"); } } }, "Persist")),
        shredder(key, async () => {
          await api.studio.remove(id, key, key);
          load(true);
          clear(detail, h("p", { class: "muted" }, "Deleted " + key));
        }),
      );
    } catch (e) {
      toast(errText(e), "err");
    }
  }
  more.addEventListener("click", () => load(false));
  pattern.addEventListener("keydown", (e) => { if ((e as KeyboardEvent).key === "Enter") load(true); });
  clear(el, h("div", { class: "browser" },
    h("div", { class: "kcol" }, h("div", { class: "row" }, pattern, h("button", { class: "btn", onclick: () => load(true) }, "Scan")), list, more),
    detail));
  load(true);
}

/** Confirm-first shredder: arm, type the key, and it completes only when the server confirms. */
function shredder(key: string, run: () => Promise<void>): HTMLElement {
  const wrap = h("div", { class: "shred" });
  const idle = () => clear(wrap, h("button", { class: "btn danger", onclick: arm }, "Delete key"));
  function arm() {
    const input = h("input", { placeholder: "Type the key name to confirm", "aria-label": "Confirm key name" }) as HTMLInputElement;
    const go = h("button", { class: "btn danger", disabled: true }, "Shred") as HTMLButtonElement;
    input.addEventListener("input", () => (go.disabled = input.value !== key));
    go.addEventListener("click", async () => {
      wrap.classList.add("shredding");
      go.disabled = true;
      try {
        await run();
      } catch (e) {
        wrap.classList.remove("shredding");
        toast("Delete failed: " + errText(e), "err");
        idle();
      }
    });
    clear(wrap, input, go, h("button", { class: "btn ghost", onclick: idle }, "Cancel"));
    input.focus();
  }
  idle();
  return wrap;
}

function consoleView(el: HTMLElement) {
  const id = state.conn!.id;
  const out = h("div", { class: "console", role: "log", "aria-live": "polite" });
  const input = h("input", { class: "cin", placeholder: "Type a command, e.g. GET user:1", "aria-label": "Command", autocomplete: "off", spellcheck: "false" }) as HTMLInputElement;
  const history: string[] = [];
  let hi = 0;
  input.addEventListener("keydown", async (e) => {
    const k = (e as KeyboardEvent).key;
    if (k === "ArrowUp" && hi > 0) input.value = history[--hi];
    if (k === "ArrowDown" && hi < history.length) input.value = history[++hi] ?? "";
    if (k !== "Enter" || !input.value.trim()) return;
    const line = input.value;
    history.push(line);
    hi = history.length;
    input.value = "";
    out.append(h("div", { class: "cmd" }, "> " + line));
    try {
      const argv = tokenize(line);
      let ok = false;
      if (needsConfirm(argv)) ok = window.confirm(argv[0].toUpperCase() + " can change or wipe server data. Run it?");
      if (needsConfirm(argv) && !ok) {
        out.append(h("div", { class: "muted" }, "cancelled"));
        return;
      }
      const r = await api.studio.command(id, argv, ok);
      const isErr = r !== null && typeof r === "object" && !Array.isArray(r) && "error" in r;
      out.append(h("pre", { class: isErr ? "rerr" : "rok" }, isErr ? "(error) " + (r as { error: string }).error : typeof r === "string" ? r : JSON.stringify(r, null, 2)));
    } catch (err) {
      out.append(h("pre", { class: "rerr" }, errText(err)));
    }
    out.scrollTop = out.scrollHeight;
  });
  clear(el, out, input);
  input.focus();
}

function infoView(el: HTMLElement) {
  const id = state.conn!.id;
  const cards = h("div", { class: "cards" });
  const raw = h("div", { class: "sections" });
  let timer = 0;
  let last: { ops: number; at: number } | null = null;
  async function tick() {
    if (!el.isConnected) {
      clearInterval(timer);
      return;
    }
    try {
      const i = await api.studio.info(id);
      const s = i.stats ?? {}, m = i.memory ?? {}, c = i.clients ?? {}, srv = i.server ?? {}, ks = i.keyspace ?? {};
      const hits = Number(s.keyspace_hits ?? 0), miss = Number(s.keyspace_misses ?? 0);
      const keys = Object.values(ks).reduce((n, v) => n + Number(/keys=(\d+)/.exec(v)?.[1] ?? 0), 0);
      const now = Date.now(), total = Number(s.total_commands_processed ?? 0);
      const ops = last ? Math.max(0, (total - last.ops) / ((now - last.at) / 1000)) : Number(s.instantaneous_ops_per_sec ?? 0);
      last = { ops: total, at: now };
      const card = (label: string, value: string) => h("div", { class: "card" }, h("div", { class: "clabel" }, label), h("div", { class: "cval" }, value));
      clear(cards,
        card("Version", srv.cmo_version ?? srv.valkey_version ?? srv.redis_version ?? "-"),
        card("Uptime", ttlText(Number(srv.uptime_in_seconds ?? 0) * 1000)),
        card("Memory used", bytes(Number(m.used_memory ?? NaN))),
        card("Max memory", Number(m.maxmemory ?? 0) ? bytes(Number(m.maxmemory)) : "unlimited"),
        card("Keys", String(keys)),
        card("Ops/sec", ops.toFixed(0)),
        card("Hit ratio", hits + miss ? ((hits / (hits + miss)) * 100).toFixed(1) + "%" : "-"),
        card("Clients", c.connected_clients ?? "-"));
      clear(raw, ...Object.entries(i).map(([sec, kv]) => h("details", {}, h("summary", {}, sec), h("dl", { class: "kv" }, ...Object.entries(kv).flatMap(([k, v]) => [h("dt", {}, k), h("dd", {}, v)])))));
    } catch (e) {
      clearInterval(timer);
      toast(errText(e), "err");
    }
  }
  clear(el, cards, raw);
  tick();
  timer = window.setInterval(tick, 2000);
}

function slowlogView(el: HTMLElement) {
  const id = state.conn!.id;
  const table = h("table", { class: "slow" });
  async function load() {
    try {
      const rows = await api.studio.slowlog(id, 100);
      clear(table,
        h("thead", {}, h("tr", {}, h("th", {}, "Id"), h("th", {}, "When"), h("th", {}, "Duration"), h("th", {}, "Command"), h("th", {}, "Client"))),
        h("tbody", {}, ...(rows.length ? rows.map((r) => h("tr", {}, h("td", {}, String(r.id)), h("td", {}, new Date(r.at * 1000).toLocaleString()), h("td", {}, (r.micros / 1000).toFixed(2) + " ms"), h("td", { class: "mono" }, r.args.join(" ")), h("td", {}, r.client))) : [h("tr", {}, h("td", { colspan: "5", class: "muted" }, "No slow commands recorded"))])));
    } catch (e) {
      toast(errText(e), "err");
    }
  }
  clear(el, h("div", { class: "row" }, h("button", { class: "btn", onclick: load }, "Refresh")), table);
  load();
}

refresh().catch((e) => toast(errText(e), "err"));
