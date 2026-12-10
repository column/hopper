"use client"

import * as React from "react"

import { cn } from "@/lib/utils"

function AnimatedCheckIcon({ checked }: { checked: boolean }) {
  const hasMounted = React.useRef(false)
  const [animation, setAnimation] = React.useState<
    "none" | "draw" | "reverse"
  >("none")

  React.useEffect(() => {
    if (!hasMounted.current) {
      hasMounted.current = true
      return
    }
    setAnimation(checked ? "draw" : "reverse")
  }, [checked])

  return (
    <svg
      className={cn(
        "size-4 text-primary",
        animation === "draw" && "animate-check-draw",
        animation === "reverse" && "animate-check-draw-reverse"
      )}
      viewBox="0 0 20 20"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
      style={{
        strokeDasharray: 1,
        strokeDashoffset: animation === "none" ? (checked ? 0 : 1) : undefined,
      }}
    >
      <path d="M14.75 6.5L8.25 13.5L5.25 10.3636" pathLength="1" />
    </svg>
  )
}

export { AnimatedCheckIcon }
