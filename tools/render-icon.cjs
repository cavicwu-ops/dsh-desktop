// Render the DeepSeek whale logo (passed as <source.svg>) into the app icon
// assets: a 512px source PNG (for go-winres) and a multi-size ICO (for the
// desktop/tray icon).
//
// The source may be any whale SVG (e.g. the official website favicon). The whale
// is ALWAYS forced to the DeepSeek brand blue, regardless of the source's own
// fill, so the app icon stays on-brand.
//
// Usage:  node tools/render-icon.cjs <source.svg> <outDir>
//
// Depends on `sharp`, which is already present under app/node_modules.
const fs = require('fs');
const path = require('path');
const sharp = require('sharp');

const ICO_SIZES = [256, 64, 48, 32, 16];
const BLUE = '#4D6BFE'; // DeepSeek brand blue

async function renderSvg(svgSource, size) {
  let svg = fs.readFileSync(svgSource, 'utf8');
  // Force the whale to the brand blue, unconditionally: drop any pre-existing
  // <style> (e.g. prefers-color-scheme media queries, or a style that sets a
  // different color) and inject our own rule. A CSS rule in <style> overrides
  // an inline fill attribute, so this wins regardless of the source.
  svg = svg.replace(/<style>[\s\S]*?<\/style>/g, '');
  svg = svg.replace(/<svg([^>]*)>/, `<svg$1><style>path { fill: ${BLUE}; }</style>`);
  // Rasterize at the exact target size (no upscale blur).
  svg = svg.replace(/width="[^"]*"/, `width="${size}"`).replace(/height="[^"]*"/, `height="${size}"`);
  return sharp(Buffer.from(svg)).png().toBuffer();
}

// Render one icon entry at the given size. The SVG is rasterized once at a
// high base resolution and then downscaled with a high-quality filter, which
// keeps the whale's fine curves crisp at 16/32px (direct SVG rasterization at
// tiny sizes renders them muddy).
async function render(svgSource, base, size) {
  return sharp(base).resize(size, size, { kernel: sharp.kernel.lanczos3 }).png().toBuffer();
}

function packIco(entries) {
  const count = entries.length;
  const header = Buffer.alloc(6 + 16 * count);
  header.writeUInt16LE(0, 0); // reserved
  header.writeUInt16LE(1, 2); // type: icon
  header.writeUInt16LE(count, 4);
  let offset = 6 + 16 * count;
  const blobs = [];
  entries.forEach((e, i) => {
    const o = 6 + 16 * i;
    const dim = e.size === 256 ? 0 : e.size; // 256 is stored as 0 per ICO spec
    header.writeUInt8(dim, o);
    header.writeUInt8(dim, o + 1);
    header.writeUInt8(0, o + 2); // color count
    header.writeUInt8(0, o + 3); // reserved
    header.writeUInt16LE(1, o + 4); // planes
    header.writeUInt16LE(32, o + 6); // bit count
    header.writeUInt32LE(e.buf.length, o + 8);
    header.writeUInt32LE(offset, o + 12);
    blobs.push(e.buf);
    offset += e.buf.length;
  });
  return Buffer.concat([header, ...blobs]);
}

async function main() {
  const svgSource = process.argv[2];
  const outDir = process.argv[3];
  if (!svgSource || !outDir) {
    console.error('usage: node render-icon.cjs <favicon.svg> <outDir>');
    process.exit(1);
  }
  fs.mkdirSync(outDir, { recursive: true });

  const big = await renderSvg(svgSource, 512);
  fs.writeFileSync(path.join(outDir, 'DeepSeekHarness.png'), big);

  const entries = [];
  for (const s of ICO_SIZES) {
    entries.push({ size: s, buf: await render(svgSource, big, s) });
  }
  fs.writeFileSync(path.join(outDir, 'DeepSeekHarness.ico'), packIco(entries));

  // High-res PNGs for the Chrome/PWA app-window and taskbar icon (Chrome
  // renders these much more crisply than the 50x50 SVG favicon).
  fs.writeFileSync(path.join(outDir, 'icon-192.png'),
    await sharp(big).resize(192, 192, { kernel: sharp.kernel.lanczos3 }).png().toBuffer());
  fs.writeFileSync(path.join(outDir, 'icon-512.png'),
    await sharp(big).resize(512, 512, { kernel: sharp.kernel.lanczos3 }).png().toBuffer());

  console.log(`wrote DeepSeekHarness.png (512), DeepSeekHarness.ico (${ICO_SIZES.join('/')}), icon-192.png, icon-512.png`);
}

main().catch((e) => { console.error(e); process.exit(1); });
