import { useEffect, useSyncExternalStore } from "react";

export type ThemeChoice = "system" | "light" | "dark";

// THEME keeps Ben's choice of light or dark on this laptop; system, the
// default, follows macOS's appearance.
const THEME = "hopper-theme";
const CHANGED = "hopper-theme-changed";

export function themeChoice(): ThemeChoice {
  const v = localStorage.getItem(THEME);
  return v === "light" || v === "dark" ? v : "system";
}

export function setThemeChoice(choice: ThemeChoice) {
  if (choice === "system") localStorage.removeItem(THEME);
  else localStorage.setItem(THEME, choice);
  window.dispatchEvent(new Event(CHANGED));
}

function subscribe(onChange: () => void): () => void {
  window.addEventListener(CHANGED, onChange);
  window.addEventListener("storage", onChange);
  return () => {
    window.removeEventListener(CHANGED, onChange);
    window.removeEventListener("storage", onChange);
  };
}

// useThemeChoice is Ben's choice, kept in step across the page's windows.
export function useThemeChoice(): ThemeChoice {
  return useSyncExternalStore(subscribe, themeChoice);
}

// useTheme puts the kit's dark class on the page as Ben's choice says,
// following the system's setting under system.
export function useTheme() {
  const choice = useThemeChoice();
  useEffect(() => {
    const dark = window.matchMedia("(prefers-color-scheme: dark)");
    const apply = () => document.documentElement.classList.toggle("dark", choice === "dark" || (choice === "system" && dark.matches));
    apply();
    dark.addEventListener("change", apply);
    return () => dark.removeEventListener("change", apply);
  }, [choice]);
}
