import { StrictMode } from "react";
import { prerender } from "react-dom/static";
import { App } from "./App";
import { Router } from "./router";
import { SessionProvider } from "./session";
export async function render(path: string) {
  const { prelude } = await prerender(<StrictMode><Router initial={path}><SessionProvider initial={null}><App /></SessionProvider></Router></StrictMode>);
  return await new Response(prelude).text();
}
