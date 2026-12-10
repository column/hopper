// macKeyBytes is what Ghostty sends for the macOS Cmd line-editing keys,
// which xterm.js has no mapping for. Null when the key isn't one of them.
export function macKeyBytes(e: { key: string; metaKey: boolean; ctrlKey: boolean; altKey: boolean; shiftKey: boolean }): string | null {
  if (!e.metaKey || e.ctrlKey || e.altKey || e.shiftKey) return null;
  switch (e.key) {
    case "Backspace":
      return "\x15";
    case "ArrowLeft":
      return "\x01";
    case "ArrowRight":
      return "\x05";
  }
  return null;
}
