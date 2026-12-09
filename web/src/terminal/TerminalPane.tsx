import { FitAddon } from "@xterm/addon-fit";
import { type ITheme, Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { useEffect, useRef, useState } from "react";
import type { OutputTarget } from "../requests/Run";
import { connectTerm, type TermStatus } from "./connection";
import { RunPane } from "./RunPane";

export type TermTab = "session" | "shell" | "output";

type XtermTab = Exclude<TermTab, "output">;

const tabs: { tab: TermTab; label: string; key: string }[] = [
  { tab: "session", label: "session", key: "s" },
  { tab: "shell", label: "shell", key: "h" },
  { tab: "output", label: "run output", key: "o" },
];

interface PaneProps {
  // The live main session; without one only run output can be shown.
  sessionId?: string;
  tab: TermTab;
  // The step whose output the output tab shows.
  output: OutputTarget | null;
  // Bumped to move focus into the active tab.
  focusRequest: number;
  onTab: (tab: TermTab) => void;
}

export function TerminalPane({ sessionId, tab, output, focusRequest, onTab }: PaneProps) {
  const [opened, setOpened] = useState<Set<TermTab>>(() => new Set([tab]));
  const [focused, setFocused] = useState(false);
  const [statuses, setStatuses] = useState<Record<XtermTab, TermStatus>>({
    session: { state: "connecting" },
    shell: { state: "connecting" },
  });

  useEffect(() => {
    setOpened((o) => (o.has(tab) ? o : new Set(o).add(tab)));
  }, [tab]);

  return (
    <section className={`term-pane${focused ? " focused" : ""}`}>
      <nav className="term-tabs">
        {tabs.map((t) => (
          <button key={t.tab} type="button" className={t.tab === tab ? "active" : ""} onClick={() => onTab(t.tab)}>
            <kbd>{t.key}</kbd> {t.label}
          </button>
        ))}
        {tab !== "output" && sessionId && <TermStatusLine status={statuses[tab]} />}
      </nav>
      {sessionId &&
        tabs
          .filter((t): t is { tab: XtermTab; label: string; key: string } => t.tab !== "output" && opened.has(t.tab))
          .map((t) => (
            <TermView
              key={`${sessionId}-${t.tab}`}
              sessionId={sessionId}
              shell={t.tab === "shell"}
              active={t.tab === tab}
              focusRequest={focusRequest}
              onFocus={setFocused}
              onStatus={(s) => setStatuses((all) => ({ ...all, [t.tab]: s }))}
            />
          ))}
      {tab !== "output" && !sessionId && <p className="term-empty">This task has no live session to attach to.</p>}
      {tab === "output" &&
        (output ? (
          <RunPane key={`${output.runId}-${output.step}`} target={output} />
        ) : (
          <p className="term-empty">No run output yet. Approve a run, or open one under Runs.</p>
        ))}
      <p className="hint term-hint">
        {focused ? "⌘b back to the page" : tab === "output" ? "s/h terminal · ` close" : "click or s/h to type · o run output · ` close"}
        {tab !== "output" && sessionId && statuses[tab].state === "closed" && " · enter reconnects"}
      </p>
    </section>
  );
}

function TermStatusLine({ status }: { status: TermStatus }) {
  switch (status.state) {
    case "live":
      return null;
    case "connecting":
      return <span className="term-status">connecting</span>;
    case "reconnecting":
      return <span className="term-status down">reconnecting: {status.reason}</span>;
    case "closed":
      return <span className="term-status down">closed: {status.reason}</span>;
  }
}

interface ViewProps {
  sessionId: string;
  shell: boolean;
  active: boolean;
  focusRequest: number;
  onFocus: (focused: boolean) => void;
  onStatus: (s: TermStatus) => void;
}

function TermView({ sessionId, shell, active, focusRequest, onFocus, onStatus }: ViewProps) {
  const host = useRef<HTMLDivElement>(null);
  const termRef = useRef<Terminal | null>(null);
  const fitRef = useRef<FitAddon | null>(null);
  const activeRef = useRef(active);
  activeRef.current = active;
  const callbacks = useRef({ onFocus, onStatus });
  callbacks.current = { onFocus, onStatus };

  useEffect(() => {
    const term = new Terminal({
      fontFamily: 'ui-monospace, "SF Mono", Menlo, monospace',
      fontSize: 13,
      cursorBlink: true,
      macOptionClickForcesSelection: true,
      theme: pageTheme(),
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(host.current!);
    termRef.current = term;
    fitRef.current = fit;
    fitIfShown(term, fit, host.current!);

    let closed = false;
    const conn = connectTerm({ sessionId, shell }, { cols: term.cols, rows: term.rows }, {
      reset: () => term.reset(),
      data: (bytes) => term.write(bytes),
      status: (s) => {
        closed = s.state === "closed";
        callbacks.current.onStatus(s);
      },
    });

    term.attachCustomKeyEventHandler((e) => {
      if (e.metaKey && !e.ctrlKey && !e.altKey && !e.shiftKey && e.key.toLowerCase() === "b") {
        if (e.type === "keydown") {
          e.preventDefault();
          term.blur();
        }
        return false;
      }
      // Claude Code reads Escape then Enter as a new line; xterm sends Shift+Enter as a plain Enter.
      if (!shell && e.key === "Enter" && e.shiftKey && !e.ctrlKey && !e.metaKey && !e.altKey) {
        if (e.type === "keydown") conn.send("\x1b\r");
        return false;
      }
      return true;
    });
    const subscriptions = [
      term.onData((data) => {
        if (closed && data === "\r") {
          conn.reconnect();
          return;
        }
        conn.send(data);
      }),
      term.onBinary((data) => conn.send(Uint8Array.from(data, (c) => c.charCodeAt(0)))),
      term.onResize(({ cols, rows }) => conn.resize(cols, rows)),
    ];
    const textarea = term.textarea;
    const focus = () => callbacks.current.onFocus(true);
    const blur = () => callbacks.current.onFocus(false);
    textarea?.addEventListener("focus", focus);
    textarea?.addEventListener("blur", blur);
    const observer = new ResizeObserver(() => fitIfShown(term, fit, host.current!));
    observer.observe(host.current!);

    return () => {
      observer.disconnect();
      textarea?.removeEventListener("focus", focus);
      textarea?.removeEventListener("blur", blur);
      subscriptions.forEach((s) => s.dispose());
      conn.close();
      term.dispose();
      termRef.current = null;
      fitRef.current = null;
      callbacks.current.onFocus(false);
    };
  }, [sessionId, shell]);

  useEffect(() => {
    if (!active || !termRef.current) return;
    fitIfShown(termRef.current, fitRef.current!, host.current!);
  }, [active]);

  useEffect(() => {
    if (active && focusRequest > 0) termRef.current?.focus();
  }, [active, focusRequest]);

  return <div ref={host} className="term-view" hidden={!active} />;
}

function fitIfShown(term: Terminal, fit: FitAddon, el: HTMLElement) {
  if (el.offsetWidth === 0 || el.offsetHeight === 0) return;
  const size = fit.proposeDimensions();
  if (!size || !Number.isFinite(size.cols) || !Number.isFinite(size.rows)) return;
  if (size.cols !== term.cols || size.rows !== term.rows) fit.fit();
}

function pageTheme(): ITheme {
  const css = getComputedStyle(document.documentElement);
  const v = (name: string) => css.getPropertyValue(name).trim();
  return {
    background: v("--bg"),
    foreground: v("--fg"),
    cursor: v("--fg"),
    cursorAccent: v("--bg"),
    selectionBackground: v("--line"),
  };
}
