// SPRITE is hopper's mark, a grasshopper in pixel art: one string per row,
// one letter per pixel, "." clear. Each letter is a shade in SHADES.
const SPRITE = [
  "...............................A",
  "..............................A.",
  ".......ff....................A..",
  "......fFFf..................A...",
  "......fFFFf................A....",
  ".....L.fFFFf..............A.....",
  ".....L..fFFFf............A......",
  ".....L...fFFFf.........hhhh.....",
  "....L.....fFFFfWWWWWWhhHHHhh....",
  "....L...WWWWfFFFfWWWWhHHHHHHh...",
  "....L..WbbbbbfFFfbbbbhHHHHEHHh..",
  "...L..WbBBBBBBffBBBBBhHHHHHHHHh.",
  "...L..bBBBBBBBBBBBBBBhHHHHHHHh..",
  "...L...bbbbbbbbbbbbbbhhhhhhhh...",
  "..L.........L....L....L..L......",
  "..L........L....L....L....L.....",
  ".LL.......LL...LL...LL...LL.....",
];

const SHADES: Record<string, string> = {
  A: "#1f6b3a", L: "#1f6b3a", f: "#1f6b3a", h: "#1f6b3a",
  W: "#256f40", b: "#256f40",
  B: "#2f9a55",
  F: "#3fb36a", H: "#3fb36a",
  E: "#0b1f12",
};

const PIXELS = SPRITE.flatMap((row, y) =>
  [...row].flatMap((c, x) => (SHADES[c] ? [{ x, y, fill: SHADES[c] }] : [])),
);

// Mark draws the grasshopper, crisp at any size: width sets it, in pixels.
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
