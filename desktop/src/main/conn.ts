// A Redis-compatible connection over TCP or TLS, used only in the main process.
import * as net from "node:net";
import * as tls from "node:tls";
import { encodeCommand, RespError, RespParser, type RespValue } from "../shared/resp.js";

export type ConnOptions = {
  host: string;
  port: number;
  tls: boolean;
  servername?: string;
  username?: string;
  password?: string;
  timeoutMs?: number;
};

type Pending = { resolve: (v: RespValue) => void; reject: (e: Error) => void };

export class Conn {
  private parser = new RespParser();
  private queue: Pending[] = [];
  private closed = false;

  private constructor(private sock: net.Socket, private timeoutMs: number) {
    sock.on("data", (chunk: Buffer) => {
      let replies: RespValue[];
      try {
        replies = this.parser.push(chunk);
      } catch (e) {
        this.fail(e as Error);
        return;
      }
      for (const r of replies) this.queue.shift()?.resolve(r);
    });
    sock.on("error", (e) => this.fail(e));
    sock.on("close", () => this.fail(new Error("connection closed")));
  }

  static async open(o: ConnOptions): Promise<Conn> {
    const timeoutMs = o.timeoutMs ?? 10_000;
    const sock = await new Promise<net.Socket>((resolve, reject) => {
      const s = o.tls
        ? tls.connect({ host: o.host, port: o.port, servername: o.servername || (net.isIP(o.host) ? undefined : o.host), rejectUnauthorized: true, minVersion: "TLSv1.2" })
        : net.connect({ host: o.host, port: o.port });
      const t = setTimeout(() => {
        s.destroy();
        reject(new Error("connect timed out"));
      }, timeoutMs);
      s.once(o.tls ? "secureConnect" : "connect", () => {
        clearTimeout(t);
        resolve(s);
      });
      s.once("error", (e) => {
        clearTimeout(t);
        reject(e);
      });
    });
    sock.setNoDelay(true);
    const c = new Conn(sock, timeoutMs);
    if (o.password) {
      const r = await c.call(o.username ? ["AUTH", o.username, o.password] : ["AUTH", o.password]);
      if (r instanceof RespError) {
        c.close();
        throw new Error("authentication failed: " + r.message);
      }
    }
    const pong = await c.call(["PING"]);
    if (pong instanceof RespError) {
      c.close();
      throw new Error(pong.message);
    }
    return c;
  }

  call(argv: string[]): Promise<RespValue> {
    if (this.closed) return Promise.reject(new Error("not connected"));
    return new Promise((resolve, reject) => {
      const t = setTimeout(() => this.fail(new Error("command timed out")), this.timeoutMs);
      this.queue.push({
        resolve: (v) => {
          clearTimeout(t);
          resolve(v);
        },
        reject: (e) => {
          clearTimeout(t);
          reject(e);
        },
      });
      this.sock.write(encodeCommand(argv));
    });
  }

  private fail(e: Error) {
    if (!this.closed) {
      this.closed = true;
      this.sock.destroy();
    }
    for (const p of this.queue.splice(0)) p.reject(e);
  }

  close() {
    this.fail(new Error("disconnected"));
  }
}
