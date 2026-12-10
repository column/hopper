import { FitAddon } from "@xterm/addon-fit";
import { type ITheme, Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { cn } from "@/lib/utils";
import { useFallbackKeys } from "~/lib/keys";
import { modalOpen } from "~/lib/keytiers";
import type { OutputTarget } from "~/components/requests/Run";
import { AskTab } from "~/components/terminal/AskTab";
import { uploadImage } from "~/api/client";
import { connectTerm, type TermStatus } from "~/components/terminal/connection";
import { imagesIn, typedPaths } from "~/components/terminal/images";
import { isToggleKey, macKeyBytes } from "~/components/terminal/mackeys";
import { RunsTab } from "~/components/terminal/RunsTab";
import { cycle } from "~/components/terminal/tabs";

const STATUS = "truncate text-[12px] text-muted-foreground";
const DOWN = "text-yellow-700 dark:text-yellow-500";

// A tab is Ben's questions to the coder, a terminal on a session (its agent,
// or a shell beside it), the task's approved commands, or a note that what it
// would show is not running.
export type TermTab = { id: string; label: string } & (
  | { kind: "ask" }
  | { kind: "xterm"; sessionId: string; shell: boolean }
  | { kind: "runs" }
  | { kind: "none"; note: string }
);

interface PaneProps {
  tabs: TermTab[];
  tab: string;
  taskId: string;
  // The step the runs tab streams; without one, the one running or latest.
  output: OutputTarget | null;
  onTab: (id: string) => void;
  onOutput: (target: OutputTarget) => void;
  // aside sits at the right of the tabs, for the tab shown.
  aside?: (tab: TermTab) => ReactNode;
  // onCompactHeight is the pane's height when it shows only the tabs and an
  // ask box with no questions yet.
  onCompactHeight?: (px: number) => void;
}

// TerminalPane is the middle of the task: questions to its coder, its agents'
// terminals, a shell, and run output. A terminal stays connected once opened, until the task changes.
export function TerminalPane({ tabs, tab, taskId, output, onTab, onOutput, aside, onCompactHeight }: PaneProps) {
  const current = tabs.find((t) => t.id === tab) ?? tabs[0];
  const [opened, setOpened] = useState<Set<string>>(() => new Set([current.id]));
  const [focused, setFocused] = useState(false);
  // Clicking a tab puts the cursor in its terminal.
  const [focusToken, setFocusToken] = useState(0);
  const [statuses, setStatuses] = useState<Record<string, TermStatus>>({});

  useEffect(() => {
    setOpened((o) => (o.has(current.id) ? o : new Set(o).add(current.id)));
  }, [current.id]);

  // q opens the Ask tab with the cursor in its box; { and } move to the tab
  // before or after, leaving the cursor on the page so they can be pressed
  // again ([ and ] belong to the cards). Keys typed in a terminal or a box
  // stay there.
  useFallbackKeys((e) => {
    const ask = tabs.find((t) => t.kind === "ask");
    if (e.key === "q" && ask) {
      onTab(ask.id);
      setFocusToken((n) => n + 1);
      return true;
    }
    if (e.key === "{" || e.key === "}") {
      setFocusToken(0);
      onTab(cycle(tabs, current.id, e.key === "}" ? 1 : -1));
      return true;
    }
    return false;
  });

  // ⌘b anywhere on the page puts the cursor in the terminal shown. In the
  // terminal, TermView takes ⌘b to leave and marks it handled, so it stops there.
  useEffect(() => {
    if (current.kind !== "xterm") return;
    const onKey = (e: KeyboardEvent) => {
      if (e.type !== "keydown" || e.defaultPrevented || !isToggleKey(e) || modalOpen()) return;
      e.preventDefault();
      setFocusToken((n) => n + 1);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [current.kind]);

  const status = statuses[current.id];
  const ask = tabs.some((t) => t.kind === "ask");
  const pane = useRef<HTMLElement>(null);
  const nav = useRef<HTMLElement>(null);
  const compact = (askHeight: number) => {
    if (!pane.current || !nav.current) return;
    const style = getComputedStyle(pane.current);
    onCompactHeight?.(parseFloat(style.paddingTop) + nav.current.offsetHeight + askHeight + parseFloat(style.paddingBottom));
  };
  return (
    <section ref={pane} className={cn("flex h-full min-h-0 flex-col px-3 pt-2 pb-2", focused && "shadow-[inset_0_2px_0_var(--color-ring)]")}>
      <nav ref={nav} className="flex flex-wrap items-center gap-1 pb-2">
        {tabs.map((t) => (
          <button
            key={t.id}
            type="button"
            className={cn(
              "inline-flex h-7 cursor-pointer items-center rounded-md px-2.5 text-[12px] text-muted-foreground",
              t.id === current.id && "bg-gray-100 text-foreground dark:bg-white/[0.07]",
            )}
            onClick={() => {
              onTab(t.id);
              setFocusToken((n) => n + 1);
            }}
          >
            {t.label}
          </button>
        ))}
        {tabs.length > 1 && <span className="ml-1 text-[11px] text-muted-foreground/70">{"{ }"} switch tabs{ask ? " · q asks" : ""}</span>}
        <div className="ml-auto flex min-w-0 flex-wrap items-center justify-end gap-3">
          {current.kind === "xterm" && status && <TermStatusLine status={status} />}
          {aside?.(current)}
        </div>
      </nav>
      {tabs
        .filter((t): t is Extract<TermTab, { kind: "xterm" }> => t.kind === "xterm" && opened.has(t.id))
        .map((t) => (
          <TermView
            key={`${t.sessionId}-${t.shell}`}
            sessionId={t.sessionId}
            shell={t.shell}
            active={t.id === current.id}
            focusToken={focusToken}
            onFocus={setFocused}
            onStatus={(st) => setStatuses((all) => ({ ...all, [t.id]: st }))}
          />
        ))}
      {tabs.some((t) => t.kind === "ask") && <AskTab taskId={taskId} active={current.kind === "ask"} focusToken={focusToken} onEmptyHeight={compact} />}
      {current.kind === "runs" && <RunsTab taskId={taskId} output={output} onOutput={onOutput} />}
      {current.kind === "none" && <p className="m-auto text-[13px] text-muted-foreground">{current.note}</p>}
      {status?.state === "closed" && <p className="mt-1.5 text-[12px] text-muted-foreground">enter reconnects</p>}
    </section>
  );
}

function TermStatusLine({ status }: { status: TermStatus }) {
  switch (status.state) {
    case "live":
      return null;
    case "connecting":
      return <span className={STATUS}>connecting</span>;
    case "reconnecting":
      return <span className={cn(STATUS, DOWN)}>reconnecting: {status.reason}</span>;
    case "closed":
      return <span className={cn(STATUS, DOWN)}>closed: {status.reason}</span>;
  }
}

interface ViewProps {
  sessionId: string;
  shell: boolean;
  active: boolean;
  focusToken: number;
  onFocus: (focused: boolean) => void;
  onStatus: (s: TermStatus) => void;
}

function TermView({ sessionId, shell, active, focusToken, onFocus, onStatus }: ViewProps) {
  const host = useRef<HTMLDivElement>(null);
  const termRef = useRef<Terminal | null>(null);
  const fitRef = useRef<FitAddon | null>(null);
  const activeRef = useRef(active);
  activeRef.current = active;
  const callbacks = useRef({ onFocus, onStatus });
  callbacks.current = { onFocus, onStatus };
  // upload says what became of the images Ben last dropped or pasted.
  const [upload, setUpload] = useState<{ state: "sending" | "failed"; text: string } | null>(null);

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
      if (isToggleKey(e)) {
        if (e.type === "keydown") {
          e.preventDefault();
          term.blur();
        }
        return false;
      }
      const mac = macKeyBytes(e);
      if (mac !== null) {
        if (e.type === "keydown") {
          e.preventDefault();
          conn.send(mac);
        }
        return false;
      }
      // Claude Code pastes an image with Ctrl+V from the clipboard of the
      // box, which has none: send the laptop's instead, if it holds one.
      if (!shell && e.key === "v" && e.ctrlKey && !e.metaKey && !e.altKey && !e.shiftKey) {
        if (e.type === "keydown") {
          e.preventDefault();
          void clipboardImages().then((images) => (images.length > 0 ? sendImages(images) : conn.send("\x16")));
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
    // Images dropped or pasted go to the box, and their paths are typed into
    // the prompt, as a local terminal types a dropped file's path: the path
    // on Ben's laptop means nothing to an agent on the box.
    const sendImages = async (images: File[]) => {
      setUpload({ state: "sending", text: images.length === 1 ? "uploading the image…" : `uploading ${images.length} images…` });
      try {
        const paths: string[] = [];
        for (const image of images) paths.push((await uploadImage(sessionId, image)).path);
        term.paste(typedPaths(paths));
        term.focus();
        setUpload(null);
      } catch (e) {
        setUpload({ state: "failed", text: `upload failed: ${e instanceof Error ? e.message : String(e)}` });
      }
    };
    // A drop anywhere on the page goes to the terminal shown: Ben drags from
    // another app, and the page's own guard keeps the file from replacing it.
    const hasFiles = (e: DragEvent) => e.dataTransfer?.types.includes("Files") ?? false;
    const dragOver = (e: DragEvent) => {
      if (!activeRef.current || !hasFiles(e)) return;
      e.preventDefault();
      e.dataTransfer!.dropEffect = "copy";
    };
    const drop = (e: DragEvent) => {
      if (!activeRef.current || !hasFiles(e)) return;
      e.preventDefault();
      const images = imagesIn([...e.dataTransfer!.items]);
      if (images.length === 0) {
        setUpload({ state: "failed", text: "only PNG, JPEG, GIF and WebP images can be dropped here" });
        return;
      }
      void sendImages(images);
    };
    const paste = (e: ClipboardEvent) => {
      const images = imagesIn([...(e.clipboardData?.items ?? [])]);
      if (images.length === 0) return;
      e.preventDefault();
      e.stopImmediatePropagation();
      void sendImages(images);
    };
    // Leaving the window, to take or find a screenshot, blurs the terminal;
    // coming back puts the cursor in it again if it had it.
    let hadFocus = false;
    const windowBlur = () => {
      hadFocus = document.activeElement === term.textarea;
    };
    const windowFocus = () => {
      if (!hadFocus || !activeRef.current) return;
      hadFocus = false;
      term.textarea?.blur();
      term.focus();
    };
    window.addEventListener("dragover", dragOver);
    window.addEventListener("drop", drop);
    window.addEventListener("blur", windowBlur);
    window.addEventListener("focus", windowFocus);
    const el = host.current!;
    el.addEventListener("paste", paste, { capture: true });
    const textarea = term.textarea;
    const focus = () => callbacks.current.onFocus(true);
    const blur = () => callbacks.current.onFocus(false);
    textarea?.addEventListener("focus", focus);
    textarea?.addEventListener("blur", blur);
    const observer = new ResizeObserver(() => fitIfShown(term, fit, host.current!));
    observer.observe(host.current!);

    return () => {
      observer.disconnect();
      window.removeEventListener("dragover", dragOver);
      window.removeEventListener("drop", drop);
      window.removeEventListener("blur", windowBlur);
      window.removeEventListener("focus", windowFocus);
      el.removeEventListener("paste", paste, { capture: true });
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
    if (active && focusToken > 0) termRef.current?.focus();
  }, [active, focusToken]);

  return (
    <div className="relative flex min-h-0 flex-1 flex-col" hidden={!active}>
      <div ref={host} className="min-h-0 flex-1" />
      {upload && (
        <p className={cn("absolute right-2 bottom-1 rounded-md bg-background px-2 py-0.5 text-[12px] shadow-sm", upload.state === "failed" ? "text-red-600 dark:text-red-400" : "text-muted-foreground")}>
          {upload.text}
          {upload.state === "failed" && (
            <button type="button" className="ml-2 underline" onClick={() => setUpload(null)}>
              dismiss
            </button>
          )}
        </p>
      )}
    </div>
  );
}

// clipboardImages reads the images on the laptop's clipboard: none when it
// holds none, or the page may not read it.
async function clipboardImages(): Promise<File[]> {
  try {
    const items = await navigator.clipboard.read();
    const images: File[] = [];
    for (const item of items) {
      const type = item.types.find((t) => t.startsWith("image/"));
      if (type) images.push(new File([await item.getType(type)], "clipboard", { type }));
    }
    return images;
  } catch {
    return [];
  }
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
    background: v("--color-background"),
    foreground: v("--color-foreground"),
    cursor: v("--color-foreground"),
    cursorAccent: v("--color-background"),
    selectionBackground: v("--color-border"),
  };
}
