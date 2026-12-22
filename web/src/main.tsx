import { StrictMode } from "react";
import { createRoot, hydrateRoot } from "react-dom/client";
import { App } from "./App";
import { Router } from "./router";
import { SessionProvider } from "./session";
import { installClickBeacon } from "./beacon";
import "./tokens.css";
import "./styles.css";

installClickBeacon();
const root = document.getElementById("root")!;
const app = <StrictMode><Router><SessionProvider><App /></SessionProvider></Router></StrictMode>;
// Public info pages arrive prerendered by cmod (data-prerender); hydrate them
// so the painted HTML stays in place. Everything else renders from scratch.
if (root.dataset.prerender && root.hasChildNodes()) hydrateRoot(root, app);
else createRoot(root).render(app);
