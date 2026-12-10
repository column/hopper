import * as React from "react"
import { ScrollArea as ScrollAreaPrimitive } from "radix-ui"

import { cn } from "@/lib/utils"

const ScrollArea = React.forwardRef<
  HTMLDivElement,
  React.ComponentProps<typeof ScrollAreaPrimitive.Root> & {
    fadeEdges?: boolean
  }
>(({ className, children, fadeEdges = false, ...props }, forwardedRef) => {
  const [showTopFade, setShowTopFade] = React.useState(false)
  const [showBottomFade, setShowBottomFade] = React.useState(false)
  const cleanupRef = React.useRef<(() => void) | null>(null)

  const rootCallbackRef = React.useCallback(
    (root: HTMLDivElement | null) => {
      if (typeof forwardedRef === "function") {
        forwardedRef(root)
      } else if (forwardedRef) {
        forwardedRef.current = root
      }

      if (cleanupRef.current) {
        cleanupRef.current()
        cleanupRef.current = null
      }

      if (!fadeEdges || !root) {
        setShowTopFade(false)
        setShowBottomFade(false)
        return
      }

      const viewport = root.querySelector(
        "[data-slot='scroll-area-viewport']"
      ) as HTMLElement | null
      if (!viewport) return

      let rafId = 0
      let lastTop = false
      let lastBottom = false

      const commit = () => {
        rafId = 0
        const { scrollTop, scrollHeight, clientHeight } = viewport
        const top = scrollTop > 2
        const bottom = scrollTop + clientHeight < scrollHeight - 2
        if (top !== lastTop) {
          lastTop = top
          setShowTopFade(top)
        }
        if (bottom !== lastBottom) {
          lastBottom = bottom
          setShowBottomFade(bottom)
        }
      }

      const schedule = () => {
        if (rafId === 0) rafId = requestAnimationFrame(commit)
      }

      commit()
      viewport.addEventListener("scroll", schedule, { passive: true })
      const observer = new ResizeObserver(schedule)
      observer.observe(viewport)

      cleanupRef.current = () => {
        viewport.removeEventListener("scroll", schedule)
        observer.disconnect()
        if (rafId !== 0) cancelAnimationFrame(rafId)
      }
    },
    [fadeEdges, forwardedRef]
  )

  // The fade gradient itself lives in CSS (see styles.css). We only push two
  // numeric custom properties onto the viewport; the browser tweens them via
  // `@property`-registered `transition`, with zero React renders per frame.
  const fadeStyle: React.CSSProperties | undefined = fadeEdges
    ? ({
        "--sa-top-fade": showTopFade ? 1 : 0,
        "--sa-bottom-fade": showBottomFade ? 1 : 0,
      } as React.CSSProperties)
    : undefined

  return (
    <ScrollAreaPrimitive.Root
      ref={rootCallbackRef}
      data-slot="scroll-area"
      data-fade-edges={fadeEdges ? "true" : undefined}
      className={cn("relative overflow-hidden rounded-[8px]", className)}
      {...props}
    >
      <ScrollAreaPrimitive.Viewport
        data-slot="scroll-area-viewport"
        className="h-full max-h-[inherit] w-full rounded-[inherit] transition-[color,box-shadow] outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:outline-1"
        style={fadeStyle}
      >
        {children}
      </ScrollAreaPrimitive.Viewport>
      <ScrollBar />
      <ScrollAreaPrimitive.Corner />
    </ScrollAreaPrimitive.Root>
  )
})
ScrollArea.displayName = "ScrollArea"

function ScrollBar({
  className,
  orientation = "vertical",
  ...props
}: React.ComponentProps<typeof ScrollAreaPrimitive.ScrollAreaScrollbar>) {
  return (
    <ScrollAreaPrimitive.ScrollAreaScrollbar
      data-slot="scroll-area-scrollbar"
      orientation={orientation}
      className={cn(
        "flex touch-none p-px transition-colors select-none",
        orientation === "vertical" &&
          "h-full w-2.5 border-l border-l-transparent",
        orientation === "horizontal" &&
          "h-2.5 flex-col border-t border-t-transparent",
        className
      )}
      {...props}
    >
      <ScrollAreaPrimitive.ScrollAreaThumb
        data-slot="scroll-area-thumb"
        className="relative flex-1 rounded-full bg-border"
      />
    </ScrollAreaPrimitive.ScrollAreaScrollbar>
  )
}

export { ScrollArea, ScrollBar }
