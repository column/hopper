// SPRITE is hopper's mark in pixel art: a factory hopper on its frame, a heap
// of work on top and pieces dropping from its chute. One string per row, one
// letter per pixel, "." clear; each letter is a shade in SHADES.
const SPRITE = [
  "..........mmmm............",
  "........mmMMmmmm..........",
  "......mmMMMMMMmmmm........",
  ".KKKKKKKKKKKKKKKKKKKKKKKK.",
  "..KHSSSSSSSSSSSSSSSSSSDK..",
  "..KHSSSSSSSSSSSSSSSSSSDK..",
  "..KKKKKKKKKKKKKKKKKKKKKK..",
  "..KHSSSSSSSSSSSSSSSSSSDK..",
  "..KHSSSSSSSSSSSSSSSSSSDK..",
  "..KKHSSSSSSSSSSSSSSSSDKK..",
  "..K.KHSSSSSSSSSSSSSSDK.K..",
  "..K..KHSSSSSSSSSSSSDK..K..",
  "..K...KHSSSSSSSSSSDK...K..",
  "..K....KHSSSSSSSSDK....K..",
  "..KKKKKKKHSSSSSSDKKKKKKK..",
  "..K......KHSSSSDK......K..",
  "..K.......KGGGGK.......K..",
  "..K........KDDK........K..",
  "..K.........mm.........K..",
  "..K....................K..",
  "..K.........mm.........K..",
  "..K....................K..",
  "..K.........mm.........K..",
  ".KKK..................KKK.",
];

const SHADES: Record<string, string> = {
  K: "#1f2328",
  D: "#57606a",
  G: "#3d444d",
  S: "#8b949e",
  H: "#c9d1d9",
  m: "#3b5bdb",
  M: "#5c7cfa",
};

const PIXELS = SPRITE.flatMap((row, y) =>
  [...row].flatMap((c, x) => (SHADES[c] ? [{ x, y, fill: SHADES[c] }] : [])),
);

// Mark draws the hopper, crisp at any size: width sets it, in pixels.
export function Mark({ width, className }: { width: number; className?: string }) {
  const w = SPRITE[0].length;
  const h = SPRITE.length;
  return (
    <svg
      aria-hidden
      width={width}
      height={(width * h) / w}
      viewBox={`0 0 ${w} ${h}`}
      shapeRendering="crispEdges"
      className={className}
    >
      {PIXELS.map((p) => (
        <rect key={`${p.x},${p.y}`} x={p.x} y={p.y} width={1} height={1} fill={p.fill} />
      ))}
    </svg>
  );
}
