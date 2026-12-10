import * as React from "react"

import { InputCopyWrapper } from "@/components/ui/input"
import { cn } from "@/lib/utils"

// `field-sizing: content` sizes the width to the text too, so a long unbroken value would widen auto grid tracks; inline-size
// containment keeps the width coming from the container while the height still follows the wrapped text.
// Firefox and older Safari lack `field-sizing`, so auto-growing textareas size themselves to their scroll height there.
const supportsFieldSizing = typeof CSS !== "undefined" && CSS.supports("field-sizing", "content")

type TextareaProps = React.ComponentPropsWithoutRef<"textarea"> & {
  variant?: "default" | "copy"
  /** Starts at an Input's height and grows a line at a time as the text wraps. */
  autoGrow?: boolean
  /** With `maxLength`, counts down the characters left in the corner. */
  showCount?: boolean
  /** Like Input's: a button by the first line copies the value. `className` then styles the wrapper. */
  showCopyButton?: boolean
  /** Accessible name for the copy button. Defaults to "Copy". */
  copyButtonLabel?: string
}

const Textarea = React.forwardRef<HTMLTextAreaElement, TextareaProps>(function Textarea(
  { className, variant = "default", autoGrow = false, showCount = false, showCopyButton = false, copyButtonLabel, onFocus, onChange, ...props },
  ref
) {
  const innerRef = React.useRef<HTMLTextAreaElement>(null)
  React.useImperativeHandle(ref, () => innerRef.current as HTMLTextAreaElement, [])
  const [uncontrolledLength, setUncontrolledLength] = React.useState(
    () => String(props.defaultValue ?? "").length
  )
  const length =
    props.value !== undefined ? String(props.value).length : uncontrolledLength
  const hasCount = showCount && props.maxLength !== undefined

  React.useLayoutEffect(() => {
    const el = innerRef.current
    if (!autoGrow || supportsFieldSizing || !el) {
      return
    }
    el.style.height = "auto"
    el.style.height = `${el.scrollHeight}px`
  }, [autoGrow, props.value, uncontrolledLength])

  const handleFocus = React.useCallback(
    (e: React.FocusEvent<HTMLTextAreaElement>) => {
      if (variant === "copy") {
        e.currentTarget.select()
      }
      onFocus?.(e)
    },
    [variant, onFocus]
  )

  const textarea = (
    <textarea
      ref={innerRef}
      data-slot="textarea"
      data-variant={variant}
      rows={autoGrow ? 1 : undefined}
      className={cn(
        "flex field-sizing-content [contain:inline-size] min-h-16 w-full rounded-lg px-4 py-3 text-sm text-gray-600 caret-blue-500 leading-5 dark:text-gray-100 shadow-[inset_0_1px_1px_rgb(0_0_0/0.075),inset_0_2px_4px_rgb(0_0_0/0.025),0_0_0_var(--input-ring-size)_var(--input-ring-color)] transition-[--input-border-color,--input-ring-color,--input-ring-size,color,background-color] duration-200 outline-none selection:bg-blue-100 selection:text-inherit placeholder:text-[rgb(175_176_179)] hover:placeholder:text-[rgb(138_140_145)] focus-visible:placeholder:text-[rgb(138_140_145)] focus-visible:bg-white dark:focus-visible:bg-input/30 focus-visible:[--input-border-color:var(--color-blue-500)] focus-visible:[--input-ring-color:rgb(69_117_205/0.15)] focus-visible:[--input-ring-size:3px] dark:focus-visible:[--input-border-color:var(--color-blue-500)] dark:focus-visible:[--input-ring-color:oklch(0.541_0.167_262.9/0.25)] disabled:pointer-events-none disabled:cursor-not-allowed disabled:opacity-50 aria-invalid:[--input-border-color:var(--color-destructive)] aria-invalid:[--input-ring-color:oklch(0.469_0.173_10.9/0.2)] aria-invalid:[--input-ring-size:3px] dark:selection:bg-blue-800/50 dark:aria-invalid:[--input-ring-color:oklch(0.469_0.173_10.9/0.4)]",
        variant === "copy"
          ? "bg-white inset-shadow-input-copy hover:[--input-border-color:rgb(43_49_67/0.125)] dark:bg-input/30 dark:[--input-border-color:rgb(255_255_255/0.1)] dark:inset-shadow-[0_0_0_1px_var(--input-border-color)] dark:hover:[--input-border-color:rgb(255_255_255/0.2)]"
          : "bg-[rgb(87_90_100/0.04)] inset-shadow-input hover:bg-[rgb(87_90_100/0.06)] hover:[--input-border-color:rgb(43_49_67/0.125)] dark:bg-input/30 dark:[--input-border-color:rgb(255_255_255/0.1)] dark:inset-shadow-[0_0_0_1px_var(--input-border-color)] dark:hover:[--input-border-color:rgb(255_255_255/0.2)]",
        autoGrow && "min-h-10 resize-none overflow-hidden py-2.5",
        hasCount && "pr-12",
        showCopyButton &&
          "pr-9 group-hover/input-copy:not-focus:[--input-border-color:var(--color-gray-300)] dark:group-hover/input-copy:not-focus:[--input-border-color:rgb(255_255_255/0.2)]",
        !showCopyButton && className
      )}
      onFocus={handleFocus}
      onChange={(e) => {
        setUncontrolledLength(e.currentTarget.value.length)
        onChange?.(e)
      }}
      {...props}
    />
  )

  if (showCopyButton) {
    return (
      <InputCopyWrapper inputRef={innerRef} inputSize="sm" multiline copyButtonLabel={copyButtonLabel} className={className}>
        {textarea}
      </InputCopyWrapper>
    )
  }

  if (!hasCount) {
    return textarea
  }

  return (
    <div data-slot="textarea-counter" className="relative w-full">
      {textarea}
      <span
        aria-hidden
        className="pointer-events-none absolute right-3 bottom-3 text-xs leading-4 font-medium text-gray-400 dark:text-gray-500"
      >
        {Math.max(0, (props.maxLength ?? 0) - length)}
      </span>
    </div>
  )
})

export { Textarea }
