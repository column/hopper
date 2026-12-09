export type TermStatus =
  | { state: "connecting" }
  | { state: "live" }
  | { state: "reconnecting"; reason: string }
  | { state: "closed"; reason: string };

export interface TermHandlers {
  // reset is called before a connection's first output: tmux repaints the
  // whole screen on attach.
  reset: () => void;
  data: (bytes: Uint8Array) => void;
  status: (s: TermStatus) => void;
}

export interface TermConnection {
  send: (data: string | Uint8Array<ArrayBuffer>) => void;
  resize: (cols: number, rows: number) => void;
  reconnect: () => void;
  close: () => void;
}

const firstRetry = 1000;
const maxRetry = 10_000;
const normalClosure = 1000;
const unsupportedData = 1003;
const policyViolation = 1008;
const refusedBase = 4000;

// A clean end (the tmux client exited), a refusal from the daemon or a
// revoked pairing will not be fixed by trying again.
function retryable(code: number): boolean {
  return code !== normalClosure && code !== unsupportedData && code !== policyViolation && code < refusedBase;
}

function describeClose(e: CloseEvent): string {
  if (e.reason) return e.reason;
  if (e.code === 1006) return "the connection to hopper up dropped";
  return `closed with code ${e.code}`;
}

export interface TermTarget {
  sessionId: string;
  shell: boolean;
}

export interface TermSize {
  cols: number;
  rows: number;
}

function termURL(target: TermTarget, size: TermSize): string {
  const q = new URLSearchParams({ cols: String(size.cols), rows: String(size.rows) });
  if (target.shell) q.set("shell", "1");
  const scheme = location.protocol === "https:" ? "wss:" : "ws:";
  return `${scheme}//${location.host}/api/term/${encodeURIComponent(target.sessionId)}?${q}`;
}

// connectTerm keeps the latest size: a resize while a socket is still
// connecting is sent once it opens, so tmux and xterm never disagree.
export function connectTerm(target: TermTarget, initial: TermSize, h: TermHandlers): TermConnection {
  const encoder = new TextEncoder();
  let size = initial;
  let socket: WebSocket | null = null;
  let retryDelay = firstRetry;
  let retryTimer: number | undefined;
  let stopped = false;

  const open = () => {
    clearTimeout(retryTimer);
    retryTimer = undefined;
    h.status({ state: "connecting" });
    const asked = size;
    const ws = new WebSocket(termURL(target, asked));
    ws.binaryType = "arraybuffer";
    socket = ws;
    let fresh = true;
    ws.onopen = () => {
      retryDelay = firstRetry;
      if (size !== asked) sendResize(ws);
      h.status({ state: "live" });
    };
    ws.onmessage = (e) => {
      if (!(e.data instanceof ArrayBuffer)) return;
      if (fresh) {
        fresh = false;
        h.reset();
      }
      h.data(new Uint8Array(e.data));
    };
    ws.onclose = (e) => {
      if (socket !== ws) return;
      socket = null;
      if (stopped) return;
      const reason = describeClose(e);
      if (!retryable(e.code)) {
        h.status({ state: "closed", reason });
        return;
      }
      h.status({ state: "reconnecting", reason });
      retryTimer = setTimeout(open, retryDelay);
      retryDelay = Math.min(retryDelay * 2, maxRetry);
    };
  };

  const live = () => socket !== null && socket.readyState === WebSocket.OPEN;
  const sendResize = (ws: WebSocket) => ws.send(JSON.stringify({ type: "resize", cols: size.cols, rows: size.rows }));

  open();
  return {
    send: (data) => {
      if (live()) socket!.send(typeof data === "string" ? encoder.encode(data) : data);
    },
    resize: (cols, rows) => {
      size = { cols, rows };
      if (live()) sendResize(socket!);
    },
    reconnect: () => {
      if (socket === null) open();
    },
    close: () => {
      stopped = true;
      clearTimeout(retryTimer);
      socket?.close(normalClosure, "the pane closed");
      socket = null;
    },
  };
}
