import { afterAll, describe, expect, test } from "bun:test";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { makePng, startFakeServer } from "./helpers.ts";

const TOKEN = "cli-secret-token";
const cliPath = join(import.meta.dir, "..", "src", "cli.ts");
const dir = mkdtempSync(join(tmpdir(), "thumbnails-cli-"));
const servers: { stop(): void }[] = [];
afterAll(() => {
  servers.forEach((s) => s.stop());
  rmSync(dir, { recursive: true, force: true });
});

/** Run the CLI as a subprocess with an explicit env, in an empty cwd, so no real .env is read. */
async function runCli(args: string[], env: Record<string, string>) {
  const proc = Bun.spawn([process.execPath, cliPath, ...args], {
    cwd: dir,
    env: { PATH: process.env.PATH ?? "", THUMBNAILS_DOTENV: join(dir, "none.env"), ...env },
    stdout: "pipe",
    stderr: "pipe",
  });
  const [stdout, stderr] = await Promise.all([new Response(proc.stdout).text(), new Response(proc.stderr).text()]);
  const code = await proc.exited;
  return { code, stdout, stderr };
}

async function writeImage(name: string, width: number, height: number): Promise<string> {
  const path = join(dir, name);
  writeFileSync(path, await makePng(width, height, false));
  return path;
}

describe("cli", () => {
  test("prints the Markdown snippet (AC-9)", async () => {
    const server = startFakeServer();
    servers.push(server);
    const image = await writeImage("shot.png", 1000, 500);
    const r = await runCli([image], { IMGBED_BASE_URL: server.url, IMGBED_API_TOKEN: TOKEN });
    expect(r.stderr).toBe("");
    expect(r.code).toBe(0);
    expect(server.requests).toHaveLength(3); // 320, 640 and lossless
    expect(r.stdout.trim()).toBe(
      `[![shot](${server.url}/file/thumbnails/shot-640.webp)](${server.url}/file/thumbnails/shot-full.webp)`,
    );
  });

  test("--json prints url, width, height and bytes for each file (AC-9)", async () => {
    const server = startFakeServer();
    servers.push(server);
    const image = await writeImage("j.png", 1000, 500);
    const r = await runCli([image, "--json"], { IMGBED_BASE_URL: server.url, IMGBED_API_TOKEN: TOKEN });
    expect(r.code).toBe(0);
    const rows = JSON.parse(r.stdout) as { name: string; url: string; width: number; height: number; bytes: number }[];
    expect(rows.map((x) => x.width)).toEqual([320, 640, 1000]);
    expect(rows.map((x) => x.height)).toEqual([160, 320, 500]);
    for (const row of rows) {
      expect(row.url.startsWith(server.url)).toBe(true);
      expect(row.bytes).toBeGreaterThan(0);
    }
  });

  test("a missing base URL names the variable (AC-7)", async () => {
    const r = await runCli([await writeImage("e.png", 100, 100)], {});
    expect(r.code).not.toBe(0);
    expect(r.stderr).toContain("IMGBED_BASE_URL");
  });

  test("reads the dotenv file named by THUMBNAILS_DOTENV (AC-7)", async () => {
    const server = startFakeServer();
    servers.push(server);
    const envFile = join(dir, "custom.env");
    writeFileSync(envFile, `IMGBED_BASE_URL=${server.url}\nIMGBED_API_TOKEN=${TOKEN}\nIMGBED_UPLOAD_FOLDER=from-file\n`);
    const r = await runCli([await writeImage("h.png", 100, 100)], { THUMBNAILS_DOTENV: envFile });
    expect(r.code).toBe(0);
    expect(server.requests[0]!.query.get("uploadFolder")).toBe("from-file");
    expect(server.requests[0]!.authorization).toBe(`Bearer ${TOKEN}`);
  });

  test("another input type exits non-zero with the allowed types on stderr (AC-4)", async () => {
    const server = startFakeServer();
    servers.push(server);
    const path = join(dir, "notes.txt");
    writeFileSync(path, "hello");
    const r = await runCli([path], { IMGBED_BASE_URL: server.url, IMGBED_API_TOKEN: TOKEN });
    expect(r.code).not.toBe(0);
    expect(r.stderr).toContain("PNG, JPEG or WebP");
    expect(server.requests).toHaveLength(0);
  });

  test("an upload error exits non-zero and no output has the token (AC-8)", async () => {
    const server = startFakeServer(() => new Response(`denied for ${TOKEN}`, { status: 500 }));
    servers.push(server);
    const r = await runCli([await writeImage("f.png", 1000, 500)], {
      IMGBED_BASE_URL: server.url,
      IMGBED_API_TOKEN: TOKEN,
    });
    expect(r.code).not.toBe(0);
    expect(r.stderr).toContain("500");
    expect(r.stderr).toContain("denied");
    expect(r.stdout).not.toContain(TOKEN);
    expect(r.stderr).not.toContain(TOKEN);
  });

  test("a successful response that echoes the token prints nothing with it, in both modes (AC-8)", async () => {
    const server = startFakeServer((_i, r) =>
      Response.json([{ publicUrl: `https://cdn.example.com/${r.fileName}?t=${TOKEN}` }]),
    );
    servers.push(server);
    const image = await writeImage("leak.png", 1000, 500);
    for (const args of [[image], [image, "--json"]]) {
      const r = await runCli(args, { IMGBED_BASE_URL: server.url, IMGBED_API_TOKEN: TOKEN });
      expect(r.code).not.toBe(0);
      expect(r.stdout).toBe("");
      expect(r.stderr).not.toContain(TOKEN);
    }
  });

  test("a missing token names the variable (AC-7)", async () => {
    const r = await runCli([await writeImage("g.png", 100, 100)], { IMGBED_BASE_URL: "http://127.0.0.1:1" });
    expect(r.code).not.toBe(0);
    expect(r.stderr).toContain("IMGBED_API_TOKEN");
  });
});
