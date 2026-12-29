import sharp, { type Metadata } from "sharp";

export interface Output {
  name: string;
  buffer: Buffer;
  width: number;
  height: number;
  bytes: number;
}

export interface Processed {
  thumbnails: Output[];
  lossless: Output;
}

export const THUMBNAIL_WIDTHS = [320, 640, 1280] as const;
export const ALLOWED_FORMATS = ["png", "jpeg", "webp"] as const;
const QUALITY = 80;

function describe(name: string, buffer: Buffer, width: number, height: number): Output {
  return { name, buffer, width, height, bytes: buffer.length };
}

/**
 * Make lossy WebP thumbnails and one lossless WebP. The input type comes from the
 * image data, not from a file name. Only the first frame of an animation is used.
 */
export async function processImage(input: Buffer, baseName = "image"): Promise<Processed> {
  let meta: Metadata;
  try {
    meta = await sharp(input).metadata();
  } catch {
    throw new Error("The input is not an image. Use a PNG, JPEG or WebP file.");
  }
  if (!meta.format || !(ALLOWED_FORMATS as readonly string[]).includes(meta.format)) {
    throw new Error(`The input type "${meta.format ?? "unknown"}" is not allowed. Use PNG, JPEG or WebP.`);
  }

  // Auto-orient first. The size after orientation is the size that counts.
  // The intermediate is PNG so a JPEG or WebP input is not encoded lossy a second time.
  const oriented = await sharp(input).rotate().png().toBuffer({ resolveWithObject: true });
  const { width: fullWidth, height: fullHeight } = oriented.info;

  const thumbnails: Output[] = [];
  for (const width of THUMBNAIL_WIDTHS) {
    if (width >= fullWidth) continue;
    const { data, info } = await sharp(oriented.data)
      .resize({ width, withoutEnlargement: true })
      .webp({ quality: QUALITY })
      .toBuffer({ resolveWithObject: true });
    thumbnails.push(describe(`${baseName}-${width}.webp`, data, info.width, info.height));
  }

  const lossless = await sharp(oriented.data)
    .webp({ lossless: true, exact: true })
    .toBuffer({ resolveWithObject: true });
  return {
    thumbnails,
    lossless: describe(`${baseName}-full.webp`, lossless.data, lossless.info.width, lossless.info.height),
  };
}
