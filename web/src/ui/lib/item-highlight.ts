// Fades a ::before layer's opacity instead of the row's background-color, which Chrome
// sometimes flashes for a frame when the transition ends.
export const itemHighlight =
  "relative isolate before:pointer-events-none before:absolute before:inset-0 before:-z-1 before:rounded-[inherit] before:opacity-0 before:transition-opacity before:duration-150"
