import { afterAll, describe, expect, test } from "bun:test";
import { tmpdir } from "node:os";
import type { Config } from "../src/config.ts";
import { toMarkdown, type Uploaded } from "../src/markdown.ts";
import { DEFAULT_PORT, LOOPBACK_HOST, startServer } from "../src/server.ts";
import { makePng, startFakeServer } from "./helpers.ts";

// Includes reserved URL characters so encodeURIComponent(TOKEN) differs from TOKEN.
const TOKEN = "server/secret+token=42";
const ENCODED_TOKEN = encodeURIComponent(TOKEN);

const cleanups: (() => void)[] = [];
afterAll(() => {
  for (const stop of cleanups) stop();
});

function startTestApp(fakeUrl: string, onError?: (message: string) => void) {
  const config: Config = {
    baseUrl: fakeUrl,
    token: TOKEN,
    channel: "cfr2",
    folder: "thumbnails",
  };
  const server = startServer({ config, port: 0, onError });
  cleanups.push(() => void server.stop(true));
  return server;
}

describe("server", () => {
  test("binds to the IPv4 loopback address only and defaults to port 8790 (AC-6)", () => {
    const fake = startFakeServer();
    cleanups.push(() => fake.stop());
    const server = startTestApp(fake.url);

    expect(LOOPBACK_HOST).toBe("127.0.0.1");
    expect(DEFAULT_PORT).toBe(8790);
    expect(server.hostname).toBe("127.0.0.1");
    expect(server.port).toBeGreaterThan(0);
  });

  test("GET / serves public/index.html regardless of working directory (AC-2, AC-3)", async () => {
    const fake = startFakeServer();
    cleanups.push(() => fake.stop());
    const originalCwd = process.cwd();
    let server: ReturnType<typeof startTestApp>;
    try {
      process.chdir(tmpdir());
      server = startTestApp(fake.url);
    } finally {
      process.chdir(originalCwd);
    }

    const res = await fetch(`http://${LOOPBACK_HOST}:${server.port}/`);
    expect(res.status).toBe(200);
    expect(res.headers.get("content-type")).toContain("text/html");
    const html = await res.text();
    expect(html).toContain("/api/shots");
    expect(html).toContain("Copy Markdown");
    expect(html).toContain("Copy URL");
    expect(html).not.toContain("innerHTML");
  });

  test("POST /api/shots processes, uploads and returns file metadata and Markdown (AC-1)", async () => {
    const fake = startFakeServer();
    cleanups.push(() => fake.stop());
    const server = startTestApp(fake.url);

    const png = await makePng(1000, 500, false);
    const form = new FormData();
    form.append("file", new File([new Uint8Array(png)], "shot.png", { type: "image/png" }));

    const origin = `http://${LOOPBACK_HOST}:${server.port}`;
    const res = await fetch(`${origin}/api/shots`, {
      method: "POST",
      headers: { Origin: origin },
      body: form,
    });
    expect(res.status).toBe(200);

    const body = (await res.json()) as { files: Uploaded[]; markdown: string };
    expect(fake.requests).toHaveLength(3); // 320, 640 and lossless
    for (const r of fake.requests) {
      expect(r.method).toBe("POST");
      expect(r.path).toBe("/upload");
      expect(r.authorization).toBe(`Bearer ${TOKEN}`);
      expect(r.query.get("uploadChannel")).toBe("cfr2");
      expect(r.query.get("uploadFolder")).toBe("thumbnails");
      expect(r.query.get("returnFormat")).toBe("full");
    }

    expect(body.files.map((f) => f.name)).toEqual(["shot-320.webp", "shot-640.webp", "shot-full.webp"]);
    expect(body.files.map((f) => f.width)).toEqual([320, 640, 1000]);
    expect(body.files.map((f) => f.height)).toEqual([160, 320, 500]);
    for (const f of body.files) {
      expect(f.url.startsWith(fake.url)).toBe(true);
      expect(f.bytes).toBeGreaterThan(0);
    }

    const expectedMarkdown = toMarkdown("shot", body.files.slice(0, 2), body.files[2]!);
    expect(body.markdown).toBe(expectedMarkdown);
  });

  test("POST /api/shots rejects missing file, non-multipart body and disallowed types with 4xx and zero uploads (AC-4)", async () => {
    const fake = startFakeServer();
    cleanups.push(() => fake.stop());
    const server = startTestApp(fake.url);
    const base = `http://${LOOPBACK_HOST}:${server.port}`;

    // Non-multipart body
    const nonMultipart = await fetch(`${base}/api/shots`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ file: "nope" }),
    });
    expect(nonMultipart.status).toBeGreaterThanOrEqual(400);
    expect(nonMultipart.status).toBeLessThan(500);
    const nonMultipartBody = (await nonMultipart.json()) as { error: string };
    expect(nonMultipartBody.error.length).toBeGreaterThan(0);

    // Missing file field
    const missingFileForm = new FormData();
    missingFileForm.append("other", "value");
    const missingFile = await fetch(`${base}/api/shots`, {
      method: "POST",
      body: missingFileForm,
    });
    expect(missingFile.status).toBeGreaterThanOrEqual(400);
    expect(missingFile.status).toBeLessThan(500);
    const missingFileBody = (await missingFile.json()) as { error: string };
    expect(missingFileBody.error.length).toBeGreaterThan(0);

    // Disallowed content (plain text)
    const badForm = new FormData();
    badForm.append("file", new File([new Uint8Array(Buffer.from("not an image"))], "notes.txt", { type: "text/plain" }));
    const badType = await fetch(`${base}/api/shots`, {
      method: "POST",
      body: badForm,
    });
    expect(badType.status).toBeGreaterThanOrEqual(400);
    expect(badType.status).toBeLessThan(500);
    const badTypeBody = (await badType.json()) as { error: string };
    expect(badTypeBody.error).toContain("PNG, JPEG or WebP");

    expect(fake.requests).toHaveLength(0);
  });

  test("POST /api/shots returns 502 on upload error and never leaks raw or URL-encoded token (AC-5)", async () => {
    const fake = startFakeServer(
      () => new Response(`upstream rejected raw=${TOKEN} enc=${ENCODED_TOKEN}`, { status: 500 }),
    );
    cleanups.push(() => fake.stop());
    const logs: string[] = [];
    const server = startTestApp(fake.url, (msg) => logs.push(msg));

    const png = await makePng(400, 200, false);
    const form = new FormData();
    form.append("file", new File([new Uint8Array(png)], "err.png", { type: "image/png" }));

    const res = await fetch(`http://${LOOPBACK_HOST}:${server.port}/api/shots`, {
      method: "POST",
      body: form,
    });
    expect(res.status).toBe(502);
    const rawBody = await res.text();
    const parsed = JSON.parse(rawBody) as { error: string };

    expect(parsed.error).toContain("500");
    expect(parsed.error).toContain("upstream rejected");
    expect(rawBody).not.toContain(TOKEN);
    expect(rawBody).not.toContain(ENCODED_TOKEN);
    expect(logs.length).toBe(1);
    expect(logs[0]).not.toContain(TOKEN);
    expect(logs[0]).not.toContain(ENCODED_TOKEN);
  });

  test("POST /api/shots returns 502 and leaks no token when the host echoes it in a returned URL (AC-5)", async () => {
    for (const badUrl of [
      `https://cdn.example.com/file.webp?t=${TOKEN}`,
      `https://cdn.example.com/file.webp?t=${ENCODED_TOKEN}`,
    ]) {
      const fake = startFakeServer(() => Response.json([{ publicUrl: badUrl }]));
      cleanups.push(() => fake.stop());
      const logs: string[] = [];
      const server = startTestApp(fake.url, (msg) => logs.push(msg));

      const png = await makePng(400, 200, false);
      const form = new FormData();
      form.append("file", new File([new Uint8Array(png)], "leak.png", { type: "image/png" }));

      const res = await fetch(`http://${LOOPBACK_HOST}:${server.port}/api/shots`, {
        method: "POST",
        body: form,
      });
      expect(res.status).toBe(502);
      const rawBody = await res.text();
      expect(rawBody).not.toContain(TOKEN);
      expect(rawBody).not.toContain(ENCODED_TOKEN);
      expect(logs.length).toBe(1);
      expect(logs[0]).not.toContain(TOKEN);
      expect(logs[0]).not.toContain(ENCODED_TOKEN);
    }
  });

  test("POST /api/shots accepts the localhost loopback hostname origin on the bound port (AC-6)", async () => {
    const fake = startFakeServer();
    cleanups.push(() => fake.stop());
    const server = startTestApp(fake.url);

    const png = await makePng(200, 200, false);
    const form = new FormData();
    form.append("file", new File([new Uint8Array(png)], "local.png", { type: "image/png" }));

    const res = await fetch(`http://${LOOPBACK_HOST}:${server.port}/api/shots`, {
      method: "POST",
      headers: { Origin: `http://localhost:${server.port}` },
      body: form,
    });
    expect(res.status).toBe(200);
    expect(fake.requests).toHaveLength(1);
  });

  test("POST /api/shots rejects cross-origin Origin headers with 403 and zero uploads (AC-6)", async () => {
    const fake = startFakeServer();
    cleanups.push(() => fake.stop());
    const server = startTestApp(fake.url);

    const port = server.port!;
    for (const badOrigin of ["https://evil.example", `http://localhost:${port + 1}`]) {
      const png = await makePng(200, 200, false);
      const form = new FormData();
      form.append("file", new File([new Uint8Array(png)], "x.png", { type: "image/png" }));

      const res = await fetch(`http://${LOOPBACK_HOST}:${server.port}/api/shots`, {
        method: "POST",
        headers: { Origin: badOrigin },
        body: form,
      });
      expect(res.status).toBe(403);
      const body = (await res.json()) as { error: string };
      expect(body.error.length).toBeGreaterThan(0);
    }
    expect(fake.requests).toHaveLength(0);
  });

  test("returns 405 for unsupported methods and 404 for unknown paths", async () => {
    const fake = startFakeServer();
    cleanups.push(() => fake.stop());
    const server = startTestApp(fake.url);
    const base = `http://${LOOPBACK_HOST}:${server.port}`;

    const postRoot = await fetch(`${base}/`, { method: "POST" });
    expect(postRoot.status).toBe(405);

    const getApi = await fetch(`${base}/api/shots`, { method: "GET" });
    expect(getApi.status).toBe(405);

    const missing = await fetch(`${base}/nope`, { method: "GET" });
    expect(missing.status).toBe(404);
  });
});
