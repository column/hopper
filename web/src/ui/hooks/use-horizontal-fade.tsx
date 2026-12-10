"use client"

import * as React from "react"

/**
 * Tracks horizontal scroll position on a scrollable element and exposes the
 * `--sa-left-fade` / `--sa-right-fade` custom properties that drive the
 * `[data-fade-edges-x="true"]` mask-image gradient in styles.css.
 *
 * Usage:
 *   const { ref, style } = useHorizontalFade<HTMLDivElement>()
 *   <div ref={ref} style={style} data-fade-edges-x="true" className="overflow-x-auto">…</div>
 *
 * Mirrors the vertical fade logic in components/ui/scroll-area.tsx.
 */
export function useHorizontalFade<T extends HTMLElement>(): {
  ref: React.RefCallback<T>
  style: React.CSSProperties
  showLeft: boolean
  showRight: boolean
} {
  const [showLeft, setShowLeft] = React.useState(false)
  const [showRight, setShowRight] = React.useState(false)
  const cleanupRef = React.useRef<(() => void) | null>(null)

  const ref = React.useCallback((node: T | null) => {
    if (cleanupRef.current) {
      cleanupRef.current()
      cleanupRef.current = null
    }
    if (!node) {
      setShowLeft(false)
      setShowRight(false)
      return
    }

    let rafId = 0
    let lastLeft = false
    let lastRight = false

    const commit = () => {
      rafId = 0
      const { scrollLeft, scrollWidth, clientWidth } = node
      const left = scrollLeft > 2
      const right = scrollLeft + clientWidth < scrollWidth - 2
      if (left !== lastLeft) {
        lastLeft = left
        setShowLeft(left)
      }
      if (right !== lastRight) {
        lastRight = right
        setShowRight(right)
      }
    }

    const schedule = () => {
      if (rafId === 0) rafId = requestAnimationFrame(commit)
    }

    commit()
    node.addEventListener("scroll", schedule, { passive: true })
    const observer = new ResizeObserver(schedule)
    observer.observe(node)

    cleanupRef.current = () => {
      node.removeEventListener("scroll", schedule)
      observer.disconnect()
      if (rafId !== 0) cancelAnimationFrame(rafId)
    }
  }, [])

  const style = {
    "--sa-left-fade": showLeft ? 1 : 0,
    "--sa-right-fade": showRight ? 1 : 0,
  } as React.CSSProperties

  return { ref, style, showLeft, showRight }
}
