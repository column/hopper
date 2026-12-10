// Run with `npm test`, which compiles connection.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { connectTerm } from "../../../.test-out/components/terminal/connection.js";

class FakeSocket {
  static CONNECTING = 0;
  static OPEN = 1;
  static made = [];
  constructor(url) {
    this.url = url;
    this.readyState = FakeSocket.CONNECTING;
    this.sent = [];
    FakeSocket.made.push(this);
  }
  send(data) {
    if (this.readyState !== FakeSocket.OPEN) throw new Error("send before open");
    this.sent.push(data);
  }
  close() {}
  open() {
    this.readyState = FakeSocket.OPEN;
    this.onopen?.();
  }
}

globalThis.WebSocket = FakeSocket;
globalThis.location = { protocol: "http:", host: "127.0.0.1:1" };

const quiet = { reset() {}, data() {}, status() {} };

test("a resize while connecting is sent once the socket opens", () => {
  FakeSocket.made = [];
  const conn = connectTerm({ sessionId: "s-1", shell: false }, { cols: 80, rows: 24 }, quiet);
  const ws = FakeSocket.made[0];
  assert.match(ws.url, /cols=80&rows=24/);
  conn.resize(120, 40);
  ws.open();
  assert.deepEqual(ws.sent, [JSON.stringify({ type: "resize", cols: 120, rows: 40 })]);
  conn.close();
});

test("an unchanged size sends no resize on open", () => {
  FakeSocket.made = [];
  const conn = connectTerm({ sessionId: "s-1", shell: true }, { cols: 80, rows: 24 }, quiet);
  const ws = FakeSocket.made[0];
  assert.match(ws.url, /shell=1/);
  ws.open();
  assert.deepEqual(ws.sent, []);
  conn.close();
});
