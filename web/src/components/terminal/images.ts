// The images in a drop or a paste. A paste from a screenshot tool carries the
// image as a file item; a drop of files from Finder carries the files.
export function imagesIn(items: { kind: string; type: string; getAsFile(): File | null }[]): File[] {
  return items
    .filter((i) => i.kind === "file" && i.type.startsWith("image/"))
    .map((i) => i.getAsFile())
    .filter((f): f is File => f !== null);
}

// typedPaths is what a terminal types for dropped files: each path with its
// spaces escaped, then a space, so the agent's harness reads each as a file.
export function typedPaths(paths: string[]): string {
  return paths.map((p) => p.replace(/([\\ '"()])/g, "\\$1") + " ").join("");
}
