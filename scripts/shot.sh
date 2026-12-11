#!/bin/sh
# Screenshots the page in light and dark with the box's Playwright, which
# node cannot import by name: it is installed globally, outside any
# node_modules a script would search.
# Usage: scripts/shot.sh <page url> <out prefix> [text to click first] [height]
# writes <out prefix>-light.png and <out prefix>-dark.png.
set -eu
url=${1:?usage: shot.sh <page url> <out prefix> [text to click] [height]}
out=${2:?usage: shot.sh <page url> <out prefix> [text to click] [height]}
pw=$(dirname "$(readlink -f "$(command -v playwright)")")
node --input-type=module - "$url" "$out" "${3:-}" "${4:-900}" <<JS
import { chromium } from "$pw/index.mjs";
const [url, out, click, height] = process.argv.slice(2);
const browser = await chromium.launch();
for (const scheme of ["light", "dark"]) {
  const page = await browser.newPage({ viewport: { width: 1600, height: Number(height) }, colorScheme: scheme });
  await page.goto(url);
  await page.waitForTimeout(1500);
  if (click) {
    await page.getByText(click).first().click();
    await page.waitForTimeout(800);
  }
  await page.screenshot({ path: out + "-" + scheme + ".png" });
  await page.close();
}
await browser.close();
JS
echo "wrote $out-light.png and $out-dark.png"
