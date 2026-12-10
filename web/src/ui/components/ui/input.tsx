"use client"

import * as React from "react"
import { cva, type VariantProps } from "class-variance-authority"
import { Check, Copy } from "lucide-react"
import { AnimatePresence, motion } from "motion/react"

import { Button } from "@/components/ui/button"
import { cn } from "@/lib/utils"

const inputVariants = cva(
  "w-full min-w-0 rounded-lg text-sm text-gray-600 caret-blue-500 dark:text-gray-100 shadow-[inset_0_1px_1px_rgb(0_0_0/0.075),inset_0_2px_4px_rgb(0_0_0/0.025),0_0_0_var(--input-ring-size)_var(--input-ring-color)] transition-[--input-border-color,--input-ring-color,--input-ring-size,color,background-color] duration-200 outline-none selection:bg-blue-100 selection:text-inherit file:mr-3 file:cursor-pointer file:rounded-lg file:border-0 file:bg-white file:bg-[image:linear-gradient(to_bottom,rgb(255_255_255/0.7),rgb(255_255_255/0))] file:bg-blend-screen file:px-3 file:font-medium file:text-secondary-foreground file:shadow-btn-secondary file:inset-shadow-btn-secondary file:transition-colors file:duration-150 hover:file:bg-secondary-hover active:file:bg-secondary-active dark:file:bg-gray-800 dark:file:bg-[image:linear-gradient(to_bottom,rgb(255_255_255/0.06),rgb(255_255_255/0))] dark:file:text-gray-100 dark:file:inset-shadow-[0_0_0_1px_rgb(255_255_255/0.08)] dark:hover:file:bg-secondary-hover dark:active:file:bg-secondary-active placeholder:text-[rgb(175_176_179)] hover:placeholder:text-[rgb(138_140_145)] focus-visible:placeholder:text-[rgb(138_140_145)] focus-visible:bg-white dark:focus-visible:bg-input/30 focus-visible:[--input-border-color:var(--color-blue-500)] focus-visible:[--input-ring-color:rgb(69_117_205/0.15)] focus-visible:[--input-ring-size:3px] dark:focus-visible:[--input-border-color:var(--color-blue-500)] dark:focus-visible:[--input-ring-color:oklch(0.541_0.167_262.9/0.25)] disabled:pointer-events-none disabled:cursor-not-allowed disabled:opacity-50 aria-invalid:[--input-border-color:var(--color-destructive)] aria-invalid:[--input-ring-color:oklch(0.469_0.173_10.9/0.2)] aria-invalid:[--input-ring-size:3px] dark:selection:bg-blue-800/50 dark:aria-invalid:[--input-ring-color:oklch(0.469_0.173_10.9/0.4)]",
  {
    variants: {
      inputSize: {
        default: "h-10 px-4 py-0 leading-[16px] file:h-9 file:text-sm",
        sm: "h-8 px-3 py-0 leading-[16px] file:h-7 file:text-sm",
      },
      variant: {
        default: "bg-[rgb(87_90_100/0.04)] inset-shadow-input hover:bg-[rgb(87_90_100/0.06)] hover:[--input-border-color:rgb(43_49_67/0.125)] dark:bg-input/30 dark:[--input-border-color:rgb(255_255_255/0.1)] dark:inset-shadow-[0_0_0_1px_var(--input-border-color)] dark:hover:[--input-border-color:rgb(255_255_255/0.2)]",
        // Border only: drops the default variant's inner depth shadows but keeps the focus ring. Focus uses :focus, not
        // :focus-visible, because Chrome doesn't apply :focus-visible to a clicked read-only input.
        copy: "bg-white inset-shadow-input-copy shadow-[0_0_0_var(--input-ring-size)_var(--input-ring-color)] hover:[--input-border-color:rgb(43_49_67/0.125)] focus:bg-white focus:[--input-border-color:var(--color-blue-500)] focus:[--input-ring-color:rgb(69_117_205/0.15)] focus:[--input-ring-size:3px] dark:bg-input/30 dark:[--input-border-color:rgb(255_255_255/0.1)] dark:inset-shadow-[0_0_0_1px_var(--input-border-color)] dark:hover:[--input-border-color:rgb(255_255_255/0.2)] dark:focus:bg-input/30 dark:focus:[--input-border-color:var(--color-blue-500)] dark:focus:[--input-ring-color:oklch(0.541_0.167_262.9/0.25)]",
      },
    },
    defaultVariants: {
      inputSize: "default",
      variant: "default",
    },
  }
)

type InputProps = Omit<React.ComponentPropsWithoutRef<"input">, "size"> &
  VariantProps<typeof inputVariants> & {
    /** Native HTML size attribute */
    htmlSize?: number
    /**
     * When true, renders an icon button at the trailing edge of the input that
     * copies the input's current value to the clipboard. The icon flips to a
     * green check briefly to confirm. A "Copy" tooltip appears on hover.
     */
    showCopyButton?: boolean
    /** Accessible name for the copy button, e.g. "Copy routing number". Defaults to "Copy". */
    copyButtonLabel?: string
  }

const Input = React.forwardRef<HTMLInputElement, InputProps>(function Input(
  {
    className,
    type,
    inputSize = "default",
    variant = "default",
    htmlSize,
    onFocus,
    showCopyButton = false,
    copyButtonLabel,
    ...props
  },
  ref
) {
  const inputRef = React.useRef<HTMLInputElement>(null)
  // The copy button reads the value through inputRef, so expose the element instead of replacing the ref.
  React.useImperativeHandle(ref, () => inputRef.current as HTMLInputElement, [])

  const handleFocus = React.useCallback(
    (e: React.FocusEvent<HTMLInputElement>) => {
      if (variant === "copy") {
        e.currentTarget.select()
      }
      onFocus?.(e)
    },
    [variant, onFocus]
  )

  const inputElement = (
    <input
      ref={inputRef}
      type={type}
      data-slot="input"
      data-size={inputSize}
      data-variant={variant}
      size={htmlSize}
      className={cn(
        inputVariants({ inputSize, variant }),
        type === "file" &&
          "h-auto bg-transparent py-1 text-gray-500 inset-shadow-none shadow-none hover:[--input-border-color:initial] dark:bg-transparent dark:inset-shadow-none",
        showCopyButton && (inputSize === "sm" ? "pr-8" : "pr-9"),
        showCopyButton &&
          "group-hover/input-copy:not-focus:[--input-border-color:var(--color-gray-300)] dark:group-hover/input-copy:not-focus:[--input-border-color:rgb(255_255_255/0.2)]",
        !showCopyButton && className
      )}
      onFocus={handleFocus}
      {...props}
    />
  )

  if (!showCopyButton) {
    return inputElement
  }

  return (
    <InputCopyWrapper inputRef={inputRef} inputSize={inputSize} copyButtonLabel={copyButtonLabel} className={className}>
      {inputElement}
    </InputCopyWrapper>
  )
})

function InputCopyIcon({ copied }: { copied: boolean }) {
  return (
    <AnimatePresence mode="wait" initial={false}>
      {copied ? (
        <motion.span
          key="check"
          initial={{ scale: 0.5, opacity: 0 }}
          animate={{ scale: 1, opacity: 1 }}
          exit={{ scale: 0.5, opacity: 0 }}
          transition={{ duration: 0.08, ease: "easeOut" }}
          className="flex items-center justify-center"
        >
          <Check className="size-3.5 text-seafoam-700" />
        </motion.span>
      ) : (
        <motion.span
          key="copy"
          initial={{ scale: 0.5, opacity: 0 }}
          animate={{ scale: 1, opacity: 1 }}
          exit={{ scale: 0.5, opacity: 0 }}
          transition={{ duration: 0.08, ease: "easeOut" }}
          className="flex items-center justify-center"
        >
          <Copy className="size-3.5 text-gray-400 transition-colors group-hover/copy-button:text-gray-600 dark:group-hover/copy-button:text-gray-200" />
        </motion.span>
      )}
    </AnimatePresence>
  )
}

function InputCopiedLabel({ copied }: { copied: boolean }) {
  return (
    <AnimatePresence>
      {copied && (
        <motion.div
          key="copied-label"
          role="status"
          aria-live="polite"
          initial={{ opacity: 0, y: 4 }}
          animate={{ opacity: 1, y: 0 }}
          exit={{ opacity: 0, y: 4 }}
          transition={{ duration: 0.15, ease: "easeOut" }}
          className="pointer-events-none absolute bottom-full left-1/2 mb-1 -translate-x-1/2 whitespace-nowrap rounded-lg bg-popover px-2 py-1 text-xs font-medium text-seafoam-700 shadow-md ring-1 ring-black/5 dark:ring-white/15"
        >
          Copied
        </motion.div>
      )}
    </AnimatePresence>
  )
}

/** Adds the copy button to an input, or to a textarea with `multiline` (the button sits by the first line). */
function InputCopyWrapper({
  inputRef,
  inputSize,
  multiline = false,
  copyButtonLabel = "Copy",
  className,
  children,
}: {
  inputRef: React.RefObject<HTMLInputElement | HTMLTextAreaElement | null>
  inputSize: VariantProps<typeof inputVariants>["inputSize"]
  multiline?: boolean
  copyButtonLabel?: string
  className?: string
  children: React.ReactNode
}) {
  const [copied, setCopied] = React.useState(false)
  const [ghostText, setGhostText] = React.useState("")
  const [ghostKey, setGhostKey] = React.useState(0)
  const [ghostStyle, setGhostStyle] = React.useState<React.CSSProperties>({})
  const timeoutRef = React.useRef<ReturnType<typeof setTimeout> | null>(null)
  const [fade, setFade] = React.useState({ start: false, end: false })
  const backdropRef = React.useRef<HTMLDivElement>(null)
  const fadeRef = React.useRef(fade)

  React.useEffect(() => {
    return () => {
      if (timeoutRef.current) clearTimeout(timeoutRef.current)
    }
  }, [])

  const syncBackdrop = React.useCallback(() => {
    const el = inputRef.current
    const backdrop = backdropRef.current
    if (!el || !backdrop) return
    const style = getComputedStyle(el)
    backdrop.style.backgroundColor = style.backgroundColor
    backdrop.style.left = style.paddingLeft
    backdrop.style.right = style.paddingRight
  }, [inputRef])

  // Fades the edges of a single-line value that's wider than the field, on whichever side is hidden.
  const updateFade = React.useCallback(() => {
    const el = inputRef.current
    if (!el || multiline) return
    const start = el.scrollLeft > 0
    const end = el.scrollLeft + el.clientWidth < el.scrollWidth - 1
    syncBackdrop()
    if (fadeRef.current.start === start && fadeRef.current.end === end) return
    fadeRef.current = { start, end }
    setFade(fadeRef.current)
  }, [inputRef, multiline, syncBackdrop])

  // Controlled value changes don't fire input events, so re-measure after every render.
  React.useLayoutEffect(updateFade)

  React.useEffect(() => {
    // Widened from the input/textarea union, whose addEventListener overloads don't resolve to typed events.
    const el: HTMLElement | null = inputRef.current
    if (!el || multiline) return
    // Hover/focus background transitions don't re-render, so follow them frame by frame.
    let rafId = 0
    const followBackground = () => {
      syncBackdrop()
      const transitioning = el
        .getAnimations()
        .some((a) => a instanceof CSSTransition && a.transitionProperty === "background-color")
      rafId = transitioning ? requestAnimationFrame(followBackground) : 0
    }
    const handleTransitionRun = (e: TransitionEvent) => {
      if (e.propertyName === "background-color" && rafId === 0) rafId = requestAnimationFrame(followBackground)
    }
    el.addEventListener("scroll", updateFade)
    el.addEventListener("transitionrun", handleTransitionRun)
    const observer = typeof ResizeObserver === "undefined" ? undefined : new ResizeObserver(updateFade)
    observer?.observe(el)
    return () => {
      el.removeEventListener("scroll", updateFade)
      el.removeEventListener("transitionrun", handleTransitionRun)
      observer?.disconnect()
      if (rafId !== 0) cancelAnimationFrame(rafId)
    }
  }, [inputRef, multiline, updateFade, syncBackdrop])

  const handleCopy = async () => {
    const el = inputRef.current
    const value = el?.value ?? ""
    try {
      await navigator.clipboard.writeText(value)
      setCopied(true)
      // The ghost floats up from the first line only.
      setGhostText(value.split("\n")[0])
      setGhostKey((k) => k + 1)
      if (el) {
        const style = getComputedStyle(el)
        setGhostStyle({
          left: `calc(${style.borderLeftWidth} + ${style.paddingLeft})`,
          fontFamily: style.fontFamily,
          fontSize: style.fontSize,
          fontWeight: style.fontWeight,
          letterSpacing: style.letterSpacing,
          lineHeight: style.lineHeight,
        })
      }
      if (timeoutRef.current) clearTimeout(timeoutRef.current)
      timeoutRef.current = setTimeout(() => setCopied(false), 1500)
    } catch (err) {
      console.error("Failed to copy to clipboard:", err)
    }
  }

  return (
    <div
      data-slot="input-copy-wrapper"
      className={cn("group/input-copy relative inline-flex w-full items-center", className)}
      style={
        {
          "--input-copy-fade-start": fade.start ? 1 : 0,
          "--input-copy-fade-end": fade.end ? 1 : 0,
        } as React.CSSProperties
      }
    >
      {!multiline && (
        <div
          ref={backdropRef}
          data-slot="input-copy-backdrop"
          aria-hidden
          className="pointer-events-none absolute inset-y-px"
        />
      )}
      {children}
      {ghostText && (
        <div
          key={ghostKey}
          aria-hidden
          className={cn(
            "pointer-events-none absolute flex overflow-visible",
            multiline ? "top-1.5 items-start" : "inset-y-0 items-center"
          )}
          style={ghostStyle}
        >
          <span className="whitespace-pre">
            {Array.from(ghostText).map((char, i) => (
              <motion.span
                key={i}
                initial={{ y: 0, opacity: 0, filter: "blur(0px)", rotate: 0 }}
                animate={{
                  y: -28,
                  opacity: [0, 0.85, 0],
                  filter: "blur(2px)",
                  rotate: -3,
                }}
                transition={{
                  duration: 0.4,
                  delay: i * 0.012,
                  ease: "easeOut",
                  opacity: {
                    duration: 0.4,
                    delay: i * 0.012,
                    times: [0, 0.4, 1],
                    ease: "linear",
                  },
                }}
                style={{ display: "inline-block", whiteSpace: "pre" }}
              >
                {char}
              </motion.span>
            ))}
          </span>
        </div>
      )}
      <div
        className={cn(
          // flex, not block: a block wrapper puts the inline-flex button on a text line box, which nudges it off center.
          "absolute flex",
          multiline
            ? inputSize === "sm" ? "top-1" : "top-1.5"
            : "top-1/2 -translate-y-1/2",
          // Same inset as the button's top/bottom gap: (40px - 24px) / 2 = 8px; sm is (32px - 24px) / 2 = 4px.
          inputSize === "sm" ? "right-1" : "right-2"
        )}
      >
        <Button
          type="button"
          variant="muted"
          size="icon-xs"
          data-slot="input-copy-button"
          aria-label={copyButtonLabel}
          onMouseDown={(e) => e.preventDefault()}
          onClick={handleCopy}
          className={cn(
            // No border by default, so hovering the field doesn't light it up; the button's own hover adds it.
            "group/copy-button overflow-hidden rounded-[4px] shadow-none hover:shadow-btn-muted-hover dark:shadow-none dark:hover:shadow-[0_0_0_1px_rgb(255_255_255/0.08)]",
            copied ? "bg-seafoam-50 hover:bg-seafoam-50" : "hover:bg-gray-50"
          )}
        >
          <InputCopyIcon copied={copied} />
        </Button>
        <InputCopiedLabel copied={copied} />
      </div>
    </div>
  )
}

export { Input, InputCopiedLabel, InputCopyIcon, InputCopyWrapper, inputVariants }
export type { InputProps }
