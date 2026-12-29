export interface Uploaded {
  name: string;
  url: string;
  width: number;
  height: number;
  bytes: number;
}

/** The largest thumbnail, linked to the lossless file. Without a thumbnail, the lossless file is the image. */
export function toMarkdown(name: string, thumbnails: Uploaded[], lossless: Uploaded): string {
  const largest = thumbnails.reduce<Uploaded | undefined>(
    (best, item) => (best === undefined || item.width > best.width ? item : best),
    undefined,
  );
  const shown = largest ?? lossless;
  return `[![${name}](${shown.url})](${lossless.url})`;
}
