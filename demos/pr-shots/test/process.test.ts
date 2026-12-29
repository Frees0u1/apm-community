import { describe, expect, test } from "bun:test";
import sharp from "sharp";
import { processImage } from "../src/process.ts";
import { makePng, rawRgba } from "./helpers.ts";

describe("processImage", () => {
  test("a 1000 px input gets the 320 and 640 thumbnails only (AC-1)", async () => {
    const out = await processImage(await makePng(1000, 500, false));
    expect(out.thumbnails.map((t) => t.width)).toEqual([320, 640]);
    expect(out.thumbnails.map((t) => t.height)).toEqual([160, 320]);
    for (const t of out.thumbnails) {
      const meta = await sharp(t.buffer).metadata();
      expect(meta.format).toBe("webp");
      expect(meta.width).toBe(t.width);
      expect(t.bytes).toBe(t.buffer.length);
    }
  });

  test("a 2000 px input gets all three widths and never grows (AC-1)", async () => {
    const out = await processImage(await makePng(2000, 1000, false));
    expect(out.thumbnails.map((t) => t.width)).toEqual([320, 640, 1280]);
    const small = await processImage(await makePng(200, 100, false));
    expect(small.thumbnails).toEqual([]);
  });

  test("a width equal to the input width is skipped (AC-1)", async () => {
    const out = await processImage(await makePng(640, 100, false));
    expect(out.thumbnails.map((t) => t.width)).toEqual([320]);
  });

  for (const withAlpha of [false, true]) {
    test(`the lossless WebP keeps every RGBA byte, alpha=${withAlpha} (AC-2)`, async () => {
      const input = await makePng(97, 61, withAlpha);
      const out = await processImage(input);
      expect(out.lossless.width).toBe(97);
      expect(out.lossless.height).toBe(61);
      expect((await sharp(out.lossless.buffer).metadata()).format).toBe("webp");
      const a = await rawRgba(input);
      const b = await rawRgba(out.lossless.buffer);
      expect(b.width).toBe(a.width);
      expect(Buffer.compare(a.data, b.data)).toBe(0);
    });
  }

  test("no output has metadata, and EXIF orientation is applied first (AC-3)", async () => {
    // 400x200 stored, orientation 6: the picture shows as 200x400.
    const raw = await sharp({ create: { width: 400, height: 200, channels: 3, background: "#336699" } })
      .jpeg()
      .withMetadata({ orientation: 6, exif: { IFD0: { Copyright: "someone" } } })
      .toBuffer();
    expect((await sharp(raw).metadata()).orientation).toBe(6);
    const out = await processImage(raw);
    expect(out.lossless.width).toBe(200);
    expect(out.lossless.height).toBe(400);
    // The oriented width is 200, so no thumbnail applies.
    expect(out.thumbnails).toEqual([]);
    for (const o of [...out.thumbnails, out.lossless]) {
      const meta = await sharp(o.buffer).metadata();
      expect(meta.exif).toBeUndefined();
      expect(meta.icc).toBeUndefined();
      expect(meta.xmp).toBeUndefined();
      expect(meta.orientation).toBeUndefined();
    }
  });

  test("a landscape JPEG with orientation 6 swaps width and height for thumbnails (AC-3)", async () => {
    const raw = await sharp({ create: { width: 1600, height: 800, channels: 3, background: "#aa5500" } })
      .jpeg()
      .withMetadata({ orientation: 6 })
      .toBuffer();
    const out = await processImage(raw);
    expect(out.lossless.width).toBe(800);
    expect(out.lossless.height).toBe(1600);
    expect(out.thumbnails.map((t) => [t.width, t.height])).toEqual([
      [320, 640],
      [640, 1280],
    ]);
  });

  test("another input type gives an error that names the allowed types (AC-4)", async () => {
    const gif = await sharp({ create: { width: 10, height: 10, channels: 3, background: "#fff" } }).gif().toBuffer();
    await expect(processImage(gif)).rejects.toThrow(/PNG, JPEG or WebP/);
    await expect(processImage(Buffer.from("not an image"))).rejects.toThrow(/PNG, JPEG or WebP/);
  });
});
