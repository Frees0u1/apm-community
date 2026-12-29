import { readFileSync } from "node:fs";
import { basename, extname } from "node:path";
import { DEFAULT_DOTENV, loadConfig, type Config } from "./config.ts";
import { toMarkdown, type Uploaded } from "./markdown.ts";
import { processImage, type Output } from "./process.ts";
import { uploadFile, type FetchImpl } from "./upload.ts";

export const LOOPBACK_HOST = "127.0.0.1";
export const DEFAULT_PORT = 8790;

const INDEX_HTML_URL = new URL("../public/index.html", import.meta.url);

export interface StartServerOptions {
  config: Config;
  port?: number;
  fetchImpl?: FetchImpl;
  onError?: (message: string) => void;
}

function redactToken(text: string, token: string): string {
  if (!token) return text;
  let out = text.split(token).join("[redacted]");
  const encoded = encodeURIComponent(token);
  if (encoded !== token) {
    out = out.split(encoded).join("[redacted]");
    const lowerEncoded = encoded.toLowerCase();
    if (lowerEncoded !== encoded) {
      out = out.split(lowerEncoded).join("[redacted]");
    }
  }
  return out;
}

function jsonError(status: number, message: string, headers?: Record<string, string>): Response {
  return Response.json({ error: message }, { status, headers });
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

export function startServer(options: StartServerOptions) {
  const { config, port = DEFAULT_PORT, fetchImpl = fetch, onError = (msg) => console.error(msg) } = options;
  const indexHtml = readFileSync(INDEX_HTML_URL, "utf8");

  return Bun.serve({
    hostname: LOOPBACK_HOST,
    port,
    async fetch(req, server) {
      const url = new URL(req.url);

      if (url.pathname === "/") {
        if (req.method !== "GET") {
          return jsonError(405, "Method not allowed.", { Allow: "GET" });
        }
        return new Response(indexHtml, {
          status: 200,
          headers: {
            "Content-Type": "text/html; charset=utf-8",
            "X-Content-Type-Options": "nosniff",
          },
        });
      }

      if (url.pathname === "/api/shots") {
        if (req.method !== "POST") {
          return jsonError(405, "Method not allowed.", { Allow: "POST" });
        }

        const origin = req.headers.get("origin");
        const allowedOrigins = new Set([
          `http://${LOOPBACK_HOST}:${server.port}`,
          `http://localhost:${server.port}`,
        ]);
        if (origin !== null && !allowedOrigins.has(origin)) {
          return jsonError(403, "Cross-origin requests are not allowed.");
        }

        const contentType = req.headers.get("content-type") ?? "";
        if (!contentType.toLowerCase().includes("multipart/form-data")) {
          return jsonError(400, "Send a multipart/form-data request with a file field.");
        }

        let form: FormData;
        try {
          form = await req.formData();
        } catch {
          return jsonError(400, "Could not read multipart form data.");
        }

        const entry = form.get("file");
        if (!entry || typeof entry === "string") {
          return jsonError(400, "Missing multipart file field.");
        }

        const input = Buffer.from(await entry.arrayBuffer());
        const rawName = "name" in entry && typeof entry.name === "string" && entry.name ? entry.name : "image";
        const stem = basename(rawName, extname(rawName)) || "image";

        let processed: Awaited<ReturnType<typeof processImage>>;
        try {
          processed = await processImage(input, stem);
        } catch (error) {
          return jsonError(415, redactToken(errorMessage(error), config.token));
        }

        const upload = async (item: Output): Promise<Uploaded> => ({
          name: item.name,
          url: await uploadFile(config, item.name, item.buffer, fetchImpl),
          width: item.width,
          height: item.height,
          bytes: item.bytes,
        });

        try {
          const thumbnails: Uploaded[] = [];
          for (const t of processed.thumbnails) {
            thumbnails.push(await upload(t));
          }
          const lossless = await upload(processed.lossless);
          const files = [...thumbnails, lossless];
          const markdown = toMarkdown(stem, thumbnails, lossless);
          return Response.json({ files, markdown });
        } catch (error) {
          const safe = redactToken(errorMessage(error), config.token);
          onError(safe);
          return jsonError(502, safe);
        }
      }

      return jsonError(404, "Not found.");
    },
  });
}

if (import.meta.main) {
  try {
    const config = loadConfig(process.env, process.env.THUMBNAILS_DOTENV || DEFAULT_DOTENV);
    const server = startServer({ config });
    console.log(`thumbnails listening on http://${LOOPBACK_HOST}:${server.port}`);
  } catch (error) {
    process.stderr.write(`Error: ${errorMessage(error)}\n`);
    process.exit(1);
  }
}
