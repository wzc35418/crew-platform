// Generates the Crew Platform app icons (PNG + ICO) without any image library.
// Pure Node: zlib for PNG deflate, hand-written PNG/ICO containers.
// Run: node scripts/gen-icons.mjs
import zlib from 'node:zlib';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const iconsDir = path.resolve(__dirname, '..', 'src-tauri', 'icons');
fs.mkdirSync(iconsDir, { recursive: true });

const crcTable = (() => {
  const t = new Uint32Array(256);
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    t[n] = c >>> 0;
  }
  return t;
})();

function crc32(buf) {
  let c = 0xffffffff;
  for (let i = 0; i < buf.length; i++) c = crcTable[(c ^ buf[i]) & 0xff] ^ (c >>> 8);
  return (c ^ 0xffffffff) >>> 0;
}

function chunk(type, data) {
  const len = Buffer.alloc(4);
  len.writeUInt32BE(data.length, 0);
  const typeBuf = Buffer.from(type, 'ascii');
  const crcBuf = Buffer.alloc(4);
  crcBuf.writeUInt32BE(crc32(Buffer.concat([typeBuf, data])), 0);
  return Buffer.concat([len, typeBuf, data, crcBuf]);
}

function encodePng(width, height, rgba) {
  const sig = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8; // bit depth
  ihdr[9] = 6; // RGBA
  ihdr[10] = 0;
  ihdr[11] = 0;
  ihdr[12] = 0;
  const raw = Buffer.alloc((width * 4 + 1) * height);
  for (let y = 0; y < height; y++) {
    raw[y * (width * 4 + 1)] = 0; // filter: none
    rgba.copy(raw, y * (width * 4 + 1) + 1, y * width * 4, (y + 1) * width * 4);
  }
  const idat = zlib.deflateSync(raw, { level: 9 });
  return Buffer.concat([sig, chunk('IHDR', ihdr), chunk('IDAT', idat), chunk('IEND', Buffer.alloc(0))]);
}

function encodeIco(entries) {
  const header = Buffer.alloc(6);
  header.writeUInt16LE(0, 0);
  header.writeUInt16LE(1, 2); // type: icon
  header.writeUInt16LE(entries.length, 4);
  const dir = Buffer.alloc(16 * entries.length);
  let offset = 6 + dir.length;
  entries.forEach((entry, i) => {
    const b = i * 16;
    dir[b] = entry.size >= 256 ? 0 : entry.size;
    dir[b + 1] = entry.size >= 256 ? 0 : entry.size;
    dir[b + 2] = 0; // palette
    dir[b + 3] = 0;
    dir.writeUInt16LE(1, b + 4); // planes
    dir.writeUInt16LE(32, b + 6); // bpp
    dir.writeUInt32LE(entry.png.length, b + 8);
    dir.writeUInt32LE(offset, b + 12);
    offset += entry.png.length;
  });
  return Buffer.concat([header, dir, ...entries.map((e) => e.png)]);
}

// --- drawing -------------------------------------------------------------

function clamp01(v) {
  return v < 0 ? 0 : v > 1 ? 1 : v;
}

function smooth(edge0, edge1, x) {
  const t = clamp01((x - edge0) / (edge1 - edge0));
  return t * t * (3 - 2 * t);
}

function mix(a, b, t) {
  return [a[0] + (b[0] - a[0]) * t, a[1] + (b[1] - a[1]) * t, a[2] + (b[2] - a[2]) * t];
}

function roundedRectSdf(px, py, half, radius) {
  const qx = Math.abs(px) - half + radius;
  const qy = Math.abs(py) - half + radius;
  const ox = Math.max(qx, 0);
  const oy = Math.max(qy, 0);
  return Math.hypot(ox, oy) + Math.min(Math.max(qx, qy), 0) - radius;
}

/** Returns [r,g,b,a] in 0..1 at normalized coords (0..1). */
function sample(u, v) {
  const px = u - 0.5;
  const py = v - 0.5;
  const dRect = roundedRectSdf(px, py, 0.46, 0.19);
  const rectAlpha = 1 - smooth(-0.006, 0.006, dRect);
  if (rectAlpha <= 0) return [0, 0, 0, 0];

  // Diagonal blue gradient background with a soft top-left highlight.
  let col = mix([0x25, 0x63, 0xeb], [0x0e, 0x74, 0xc9], clamp01((u + v) / 2));
  const hl = clamp01(1 - Math.hypot(u - 0.22, v - 0.16) / 0.75);
  col = mix(col, [0x7d, 0xd3, 0xfc], hl * 0.28);
  // Subtle darker rim so the icon reads on light backgrounds.
  const rim = smooth(-0.02, 0.0, dRect);
  col = mix(col, [0x0b, 0x2a, 0x5c], rim * 0.35);

  // "C" ring: centered slightly left, open to the right.
  const cx = 0.47;
  const cy = 0.5;
  const dx = u - cx;
  const dy = v - cy;
  const dist = Math.hypot(dx, dy);
  const outer = 0.265;
  const inner = 0.168;
  let ang = Math.atan2(dy, dx); // -pi..pi, 0 = right
  // opening on the right: visible wedge from 38deg to 322deg (i.e. |ang| > 38deg)
  const gap = (38 * Math.PI) / 180;
  const inGap = Math.abs(ang) < gap;
  // Soft antialiased edges in the radial direction are handled by supersampling;
  // just use hard thresholds here with a tiny smooth band.
  const radial = smooth(outer + 0.045, outer - 0.045, dist) * smooth(inner - 0.045, inner + 0.045, dist);
  const wedgeEdge = smooth(gap - 0.05, gap + 0.05, Math.abs(ang));
  // round the open ends slightly: allow a little extra angle radius near ends
  const cAlpha = inGap ? 0 : radial * wedgeEdge;
  col = mix(col, [0xf8, 0xfa, 0xfc], clamp01(cAlpha));

  // Amber "crew" dot sitting in the C opening.
  const dotDist = Math.hypot(u - 0.745, v - 0.5);
  const dot = smooth(0.085, 0.06, dotDist);
  col = mix(col, [0xfb, 0xbf, 0x24], dot);

  return [col[0] / 255, col[1] / 255, col[2] / 255, rectAlpha];
}

function render(size) {
  const ss = 4; // supersampling per axis
  const big = size * ss;
  const out = Buffer.alloc(size * size * 4);
  // accumulate in premultiplied float alpha
  for (let y = 0; y < size; y++) {
    for (let x = 0; x < size; x++) {
      let r = 0,
        g = 0,
        b = 0,
        a = 0;
      for (let sy = 0; sy < ss; sy++) {
        for (let sx = 0; sx < ss; sx++) {
          const u = (x * ss + sx + 0.5) / big;
          const v = (y * ss + sy + 0.5) / big;
          const [cr, cg, cb, ca] = sample(u, v);
          r += cr * ca;
          g += cg * ca;
          b += cb * ca;
          a += ca;
        }
      }
      const n = ss * ss;
      const alpha = a / n;
      const idx = (y * size + x) * 4;
      if (alpha <= 0.0001) {
        out[idx] = 0;
        out[idx + 1] = 0;
        out[idx + 2] = 0;
        out[idx + 3] = 0;
      } else {
        out[idx] = Math.round(clamp01(r / a) * 255);
        out[idx + 1] = Math.round(clamp01(g / a) * 255);
        out[idx + 2] = Math.round(clamp01(b / a) * 255);
        out[idx + 3] = Math.round(clamp01(alpha) * 255);
      }
    }
  }
  return out;
}

function pngAt(size) {
  return encodePng(size, size, render(size));
}

const outputs = [
  ['32x32.png', 32],
  ['128x128.png', 128],
  ['128x128@2x.png', 256],
  ['icon.png', 512],
];
for (const [name, size] of outputs) {
  fs.writeFileSync(path.join(iconsDir, name), pngAt(size));
  console.log('wrote', name, size + 'x' + size);
}

const icoSizes = [16, 24, 32, 48, 64, 128, 256];
const ico = encodeIco(icoSizes.map((size) => ({ size, png: pngAt(size) })));
fs.writeFileSync(path.join(iconsDir, 'icon.ico'), ico);
console.log('wrote icon.ico', ico.length, 'bytes', icoSizes.join(','));
