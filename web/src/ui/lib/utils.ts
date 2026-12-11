import { clsx, type ClassValue } from "clsx"
import { extendTailwindMerge } from "tailwind-merge"

// hopper's type scale (src/index.css): without it, twMerge takes text-mini
// for a colour and drops it beside one.
const twMerge = extendTailwindMerge({
  extend: { theme: { text: ["mini", "meta", "note", "body", "heading", "page"] } },
})

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs))
}
