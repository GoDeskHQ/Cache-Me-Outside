// Thin client for the cmod JSON API. Cookie sessions carry a CSRF token on writes.
export class ApiError extends Error {
  constructor(public status: number, message: string, public body?: unknown) { super(message); }
}

let csrf = "";
export function setCsrf(t: string | undefined) { csrf = t ?? ""; }

export async function api<T = any>(method: string, path: string, body?: unknown, extra?: Record<string, string>): Promise<T> {
  const headers: Record<string, string> = { Accept: "application/json", ...(extra ?? {}) };
  if (body !== undefined) headers["Content-Type"] = "application/json";
  if (method !== "GET" && csrf) headers["X-CSRF-Token"] = csrf;
  const res = await fetch(path, { method, headers, credentials: "same-origin", body: body === undefined ? undefined : JSON.stringify(body) });
  if (res.status === 204) return undefined as T;
  let data: any = null;
  try { data = await res.json(); } catch { /* empty body */ }
  if (!res.ok) throw new ApiError(res.status, (data && data.error) || "Request failed (" + res.status + ")", data);
  return data as T;
}

export type User = { id: string; email: string; role: string; email_verified: boolean; two_factor_enabled: boolean; sms_consent: boolean; phone?: string };
export type Me = { user: User; is_admin: boolean; csrf_token?: string };
export type Plan = { plan: string; price_cents: number; currency: string };
export type BillingConfig = { primary_gateway: string; stripe_enabled: boolean; stripe_publishable_key: string; plans: Plan[]; backup_gateway: string; nmi_tokenization_key?: string };
export type Instance = { id: string; name: string; status: string; memory_mb: number; eviction_policy: string; encryption_provider: string; encrypted: boolean; settings: Record<string, string>; created_at: number };
export type Coupon = { code: string; percent_off: number; enabled: boolean; max_uses: number | null; uses: number; builtin: boolean };
export type Lead = { id: string; name: string; email: string; company: string; message: string; status: string; sms_consent: boolean; created_at: number; deleted_at?: number; notes?: { id: string; body: string; created_at: number }[] };

export const money = (cents: number, currency = "usd") =>
  new Intl.NumberFormat("en-US", { style: "currency", currency: currency.toUpperCase(), minimumFractionDigits: cents % 100 ? 2 : 0 }).format(cents / 100);

/** Price after a percentage coupon, in cents (matches cmod's integer math). */
export const discounted = (cents: number, pct: number) => Math.floor((cents * (100 - pct)) / 100);

export const date = (unix: number) => new Date(unix * 1000).toLocaleDateString("en-US", { year: "numeric", month: "short", day: "numeric" });
