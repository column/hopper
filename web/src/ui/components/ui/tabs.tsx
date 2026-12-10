"use client"

import * as React from "react"
import { cva, type VariantProps } from "class-variance-authority"
import { motion } from "motion/react"

import {
  Tabs as TabsPrimitive,
  TabsList as TabsListPrimitive,
  TabsTrigger as TabsTriggerPrimitive,
  TabsContent as TabsContentPrimitive,
  useTabs,
} from "@/components/animate-ui/primitives/radix/tabs"

import { cn } from "@/lib/utils"

function Tabs({
  className,
  orientation = "horizontal",
  ...props
}: React.ComponentProps<typeof TabsPrimitive>) {
  return (
    <TabsPrimitive
      data-orientation={orientation}
      orientation={orientation}
      className={cn(
        "group/tabs flex gap-2 data-[orientation=horizontal]:flex-col",
        className
      )}
      {...props}
    />
  )
}

const tabsListVariants = cva(
  "group/tabs-list inline-flex w-fit items-center justify-center rounded-lg p-[3px] text-muted-foreground group-data-[orientation=horizontal]/tabs:h-9 group-data-[orientation=vertical]/tabs:h-fit group-data-[orientation=vertical]/tabs:flex-col data-[variant=line]:rounded-none",
  {
    variants: {
      variant: {
        default: "bg-muted",
        line: "gap-1 bg-transparent",
        ghost: "bg-transparent",
      },
    },
    defaultVariants: {
      variant: "default",
    },
  }
)

const highlightSpring = { type: "spring" as const, stiffness: 500, damping: 35 }

// Context to pass variant + layout ID to triggers
type TabsListContextType = { variant: string; layoutId: string }
const TabsListContext = React.createContext<TabsListContextType>({
  variant: "default",
  layoutId: "",
})

function TabsList({
  className,
  variant = "default",
  children,
  ...props
}: React.ComponentProps<typeof TabsListPrimitive> &
  VariantProps<typeof tabsListVariants>) {
  const layoutId = React.useId()

  return (
    <TabsListContext.Provider value={{ variant: variant ?? "default", layoutId }}>
      <TabsListPrimitive
        data-variant={variant}
        className={cn(tabsListVariants({ variant }), className)}
        {...props}
      >
        {children}
      </TabsListPrimitive>
    </TabsListContext.Provider>
  )
}

function TabsTrigger({
  className,
  ...props
}: React.ComponentProps<typeof TabsTriggerPrimitive>) {
  const { value: activeValue } = useTabs()
  const { variant, layoutId } = React.useContext(TabsListContext)
  const isActive = activeValue === props.value

  return (
    <TabsTriggerPrimitive
      className={cn(
        "relative inline-flex h-[calc(100%-1px)] flex-1 cursor-pointer items-center justify-center gap-1.5 rounded-md border border-transparent px-2 py-1 text-sm font-medium whitespace-nowrap text-foreground/60 transition-colors duration-150 group-data-[orientation=vertical]/tabs:w-full group-data-[orientation=vertical]/tabs:justify-start hover:text-foreground focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:outline-1 focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-50 dark:text-muted-foreground dark:hover:text-foreground [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4",
        "data-[state=active]:text-foreground dark:data-[state=active]:text-foreground",
        className
      )}
      {...props}
    >
      {isActive && (
        <motion.span
          layoutId={`tab-highlight-${layoutId}`}
          className={cn(
            "absolute inset-0 z-0 rounded-md",
            variant === "default" &&
              "bg-background shadow-sm dark:border dark:border-input dark:bg-input/30",
            variant === "line" &&
              "inset-auto bottom-[-4px] left-0 right-0 h-0.5 rounded-full bg-foreground",
            variant === "ghost" &&
              "bg-muted dark:bg-white/[0.06]"
          )}
          transition={highlightSpring}
        />
      )}
      <span className="relative z-10">{props.children}</span>
    </TabsTriggerPrimitive>
  )
}

function TabsContent({
  className,
  ...props
}: React.ComponentProps<typeof TabsContentPrimitive>) {
  return (
    <TabsContentPrimitive
      className={cn("flex-1 outline-none", className)}
      {...props}
    />
  )
}

export { Tabs, TabsList, TabsTrigger, TabsContent, tabsListVariants }
