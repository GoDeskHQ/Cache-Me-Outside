import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App";
import { Router } from "./router";
import { SessionProvider } from "./session";
import { installClickBeacon } from "./beacon";
import "./tokens.css";
import "./styles.css";

installClickBeacon();
createRoot(document.getElementById("root")!).render(
  <StrictMode><Router><SessionProvider><App /></SessionProvider></Router></StrictMode>,
);
