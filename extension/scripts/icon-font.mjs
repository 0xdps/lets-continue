// Builds the status bar glyph (the two-bubble mark, monochrome) into a tiny icon font, which is
// how VS Code and Cursor let an extension use its own icon in the status bar: $(letscontinue-logo).
//
//   node scripts/icon-font.mjs   writes media/letscontinue-icons.ttf and media/status-icon.svg
//
// Font glyphs are filled shapes with the nonzero rule, so holes (the outline's inside, the dots,
// the caret) are drawn as contours wound opposite to the shape around them.
import { Readable } from "node:stream";
import { writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { SVGIcons2SVGFontStream } from "svgicons2svgfont";
import svg2ttf from "svg2ttf";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const CODEPOINT = 0xe001;

const area = (pts) => pts.reduce((a, [x1, y1], i) => {
  const [x2, y2] = pts[(i + 1) % pts.length];
  return a + (x1 * y2 - x2 * y1);
}, 0);

/** A closed contour, wound clockwise on screen (outer=true) or counter-clockwise (a hole). */
function contour(pts, outer) {
  const cw = area(pts) > 0; // y points down, so a positive area is clockwise on screen
  const ordered = cw === outer ? pts : [...pts].reverse();
  return "M" + ordered.map(([x, y]) => `${x.toFixed(3)} ${y.toFixed(3)}`).join("L") + "Z";
}

function roundedRect(x0, y0, x1, y1, r, steps = 6) {
  const pts = [];
  const corner = (cx, cy, from) => {
    for (let i = 0; i <= steps; i++) {
      const a = from + (Math.PI / 2) * (i / steps);
      pts.push([cx + r * Math.cos(a), cy + r * Math.sin(a)]);
    }
  };
  corner(x1 - r, y0 + r, -Math.PI / 2);
  corner(x1 - r, y1 - r, 0);
  corner(x0 + r, y1 - r, Math.PI / 2);
  corner(x0 + r, y0 + r, Math.PI);
  return pts;
}

function circle(cx, cy, r, steps = 16) {
  return Array.from({ length: steps }, (_, i) => {
    const a = (2 * Math.PI * i) / steps;
    return [cx + r * Math.cos(a), cy + r * Math.sin(a)];
  });
}

// 24 x 24, the same composition as the app icon: an outlined bubble behind, a filled one in front
// whose dots end in a typing caret.
const paths = [
  // back bubble: outline ring and its tail
  contour(roundedRect(1.5, 2.5, 15, 13, 3.2), true),
  contour(roundedRect(3.3, 4.3, 13.2, 11.2, 1.6), false),
  contour([[3.5, 12], [8, 12], [3.5, 16.5]], true),
  // front bubble, solid, with its tail
  contour(roundedRect(8.5, 9.5, 22.5, 19.5, 3.2), true),
  contour([[16.5, 19], [21, 19], [21, 23]], true),
  // two dots and the caret, cut out of the front bubble
  contour(circle(12.2, 14.5, 1.45), false),
  contour(circle(16.1, 14.5, 1.45), false),
  contour(roundedRect(18.6, 11.8, 20.3, 17.2, 0.5, 2), false),
];

const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="24" height="24"><path fill="currentColor" d="${paths.join("")}"/></svg>\n`;
writeFileSync(join(root, "media", "status-icon.svg"), svg);

const fontStream = new SVGIcons2SVGFontStream({ fontName: "letscontinue-icons", fontHeight: 1000, normalize: true, log: () => {} });
const chunks = [];
fontStream.on("data", (c) => chunks.push(c));
const done = new Promise((ok, fail) => {
  fontStream.on("end", ok);
  fontStream.on("error", fail);
});
const glyph = Readable.from([svg]);
glyph.metadata = { name: "letscontinue-logo", unicode: [String.fromCodePoint(CODEPOINT)] };
fontStream.write(glyph);
fontStream.end();
await done;

const ttf = svg2ttf(chunks.map(String).join(""), { ts: 0, description: "LetsContinue status bar icon" });
writeFileSync(join(root, "media", "letscontinue-icons.ttf"), Buffer.from(ttf.buffer));
console.log(`wrote media/letscontinue-icons.ttf (U+${CODEPOINT.toString(16).toUpperCase()}) and media/status-icon.svg`);
