# Column UI kit (vendored)

A one-time copy of the parts of Column's UI kit this page uses, so it looks
and behaves like Column's internal apps.

- Source: `frontend/packages/ui/src` in the column repo, at commit
  `aeac5d9896b8ae3f0a5b51a9d0e697313de25e9b` (2026-12-08).
- `components/ui/select.tsx` and what it imports (`animated-check-icon.tsx`,
  `lib/item-highlight.ts`, `hooks/use-vertical-fade.tsx`) were copied later,
  from the same commit.
- `components/ui/resizable.tsx` comes from
  `pkg/internalapps/templates/web/user/components/ui/resizable.tsx` at the same
  commit; the kit itself has none.
- Files are copied verbatim, so `@/` here means this directory (see
  `vite.config.ts` and `tsconfig.json`). Copy a kit file again rather than
  editing it. Two edits: `tooltip.tsx` drops an unused import, which this
  project's `noUnusedLocals` refuses, and `lib/utils.ts` teaches `cn` hopper's
  type scale (`text-mini` to `text-page`, in `src/index.css`).
- `styles.css` and `fonts/` are the kit's theme, tokens and Inter.
- Only what the page imports is kept: delete a kit file once nothing imports
  it, and copy it again when something needs it.
