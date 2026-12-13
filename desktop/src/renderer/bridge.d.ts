import type { Profile } from "../shared/profile";

type Plain = string | number | boolean | null | { error: string } | Plain[] | { [k: string]: Plain };

declare global {
  interface Window {
    cmo: {
      profiles: {
        list(): Promise<Profile[]>;
        save(p: unknown): Promise<Profile>;
        remove(id: string): Promise<void>;
        setSecret(id: string, secret: string): Promise<void>;
        hasSecret(id: string): Promise<boolean>;
      };
      secureAvailable(): Promise<boolean>;
      openControl(id: string): Promise<void>;
      studio: {
        connect(profileId: string): Promise<{ id: string }>;
        disconnect(id: string): Promise<void>;
        command(id: string, argv: string[], confirmed?: boolean): Promise<Plain>;
        scan(id: string, cursor: string, pattern: string, count: number): Promise<{ cursor: string; keys: { key: string; type: string }[] }>;
        inspect(id: string, key: string): Promise<{ key: string; type: string; ttlMs: number; length: number | null; value: Plain }>;
        setString(id: string, key: string, value: string): Promise<void>;
        setHashField(id: string, key: string, field: string, value: string): Promise<void>;
        setTTL(id: string, key: string, seconds: number): Promise<void>;
        remove(id: string, key: string, confirm: string): Promise<{ deleted: number }>;
        info(id: string): Promise<Record<string, Record<string, string>>>;
        slowlog(id: string, n: number): Promise<{ id: number; at: number; micros: number; args: string[]; client: string; name: string }[]>;
      };
    };
  }
}
export {};
