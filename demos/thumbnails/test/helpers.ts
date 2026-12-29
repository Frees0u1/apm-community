import sharp from "sharp";

export interface Recorded {
  method: string;
  path: string;
  query: URLSearchParams;
  authorization: string | null;
  fileCount: number;
  fieldNames: string[];
  fileName: string;
  fileSize: number;
}

export interface FakeServer {
  url: string;
  requests: Recorded[];
  stop(): void;
}

type Responder = (index: number, recorded: Recorded) => Response;

/** A fake image host on an ephemeral port. It records each upload request. */
export function startFakeServer(respond?: Responder): FakeServer {
  const requests: Recorded[] = [];
  const server = Bun.serve({
    port: 0,
    async fetch(req) {
      const url = new URL(req.url);
      const form = await req.formData();
      const files = [...form.entries()].filter(([, v]) => typeof v !== "string");
      const first = files[0]?.[1] as File | undefined;
      const recorded: Recorded = {
        method: req.method,
        path: url.pathname,
        query: url.searchParams,
        authorization: req.headers.get("authorization"),
        fileCount: files.length,
        fieldNames: [...form.keys()],
        fileName: first?.name ?? "",
        fileSize: first?.size ?? 0,
      };
      requests.push(recorded);
      const index = requests.length - 1;
      if (respond) return respond(index, recorded);
      return Response.json([{ src: `/file/thumbnails/${recorded.fileName}` }]);
    },
  });
  return { url: `http://127.0.0.1:${server.port}`, requests, stop: () => void server.stop(true) };
}

/** A gradient PNG made in code. Alpha varies when withAlpha is true. */
export async function makePng(width: number, height: number, withAlpha: boolean): Promise<Buffer> {
  const channels = withAlpha ? 4 : 3;
  const raw = Buffer.alloc(width * height * channels);
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) {
      const i = (y * width + x) * channels;
      raw[i] = (x * 7) % 256;
      raw[i + 1] = (y * 13) % 256;
      raw[i + 2] = (x + y) % 256;
      if (withAlpha) raw[i + 3] = x % 5 === 0 ? 0 : (x * 3 + y) % 256;
    }
  }
  return sharp(raw, { raw: { width, height, channels } }).png().toBuffer();
}

export async function rawRgba(buf: Buffer): Promise<{ data: Buffer; width: number; height: number }> {
  const { data, info } = await sharp(buf).ensureAlpha().raw().toBuffer({ resolveWithObject: true });
  return { data, width: info.width, height: info.height };
}
