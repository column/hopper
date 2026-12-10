"use client"

import * as React from "react"

/**
 * Sets `--sa-top-fade` / `--sa-bottom-fade` for the `[data-fade-edges-y="true"]` mask in styles.css. Writes to the
 * element rather than React state: a re-render moves a Radix Select's item-aligned content mid-scroll. The mask clips
 * outside the border box, so use it on a scroller inside a panel, not on a panel with its own shadow.
 */
export function useVerticalFade<T extends HTMLElement>(): React.RefCallback<T> {
  const cleanupRef = React.useRef<(() => void) | null>(null)

  return React.useCallback((node: T | null) => {
    if (cleanupRef.current) {
      cleanupRef.current()
      cleanupRef.current = null
    }
    if (!node) return

    let rafId = 0

    const commit = () => {
      rafId = 0
      const { scrollTop, scrollHeight, clientHeight } = node
      const top = scrollTop > 2
      const bottom = scrollTop + clientHeight < scrollHeight - 2
      node.style.setProperty("--sa-top-fade", top ? "1" : "0")
      node.style.setProperty("--sa-bottom-fade", bottom ? "1" : "0")
    }

    const schedule = () => {
      if (rafId === 0) rafId = requestAnimationFrame(commit)
    }

    commit()
    node.addEventListener("scroll", schedule, { passive: true })
    // Items changing at max height (e.g. filtering) only show as mutations, not resizes.
    const resizeObserver =
      typeof ResizeObserver === "undefined" ? undefined : new ResizeObserver(schedule)
    resizeObserver?.observe(node)
    const mutationObserver = new MutationObserver(schedule)
    mutationObserver.observe(node, { childList: true, subtree: true })

    cleanupRef.current = () => {
      node.removeEventListener("scroll", schedule)
      resizeObserver?.disconnect()
      mutationObserver.disconnect()
      if (rafId !== 0) cancelAnimationFrame(rafId)
    }
  }, [])
}
