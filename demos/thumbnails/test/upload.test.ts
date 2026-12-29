import { afterAll, describe, expect, test } from "bun:test";
import { uploadFile } from "../src/upload.ts";
import { startFakeServer } from "./helpers.ts";

const TOKEN = "secret-token-value";
const servers: { stop(): void }[] = [];
afterAll(() => servers.forEach((s) => s.stop()));

function cfgFor(url: string) {
  return { baseUrl: url, token: TOKEN, channel: "cfr2", folder: "thumbnails" };
}

describe("uploadFile", () => {
  test("sends the Bearer token, the query and one multipart file field (AC-5)", async () => {
    const server = startFakeServer();
    servers.push(server);
    const url = await uploadFile(cfgFor(server.url), "a.webp", Buffer.from("data"));
    expect(server.requests).toHaveLength(1);
    const r = server.requests[0]!;
    expect(r.method).toBe("POST");
    expect(r.path).toBe("/upload");
    expect(r.authorization).toBe(`Bearer ${TOKEN}`);
    expect(r.query.get("uploadChannel")).toBe("cfr2");
    expect(r.query.get("uploadFolder")).toBe("thumbnails");
    expect(r.query.get("returnFormat")).toBe("full");
    expect(r.fieldNames).toEqual(["file"]);
    expect(r.fileCount).toBe(1);
    expect(r.fileName).toBe("a.webp");
    expect(r.fileSize).toBe(4);
    expect(url).toBe(`${server.url}/file/thumbnails/a.webp`);
  });

  test("uses publicUrl when the response has it (AC-6)", async () => {
    const server = startFakeServer(() =>
      Response.json([{ src: "/file/x.webp", publicUrl: "https://cdn.example.com/x.webp" }]),
    );
    servers.push(server);
    expect(await uploadFile(cfgFor(server.url), "x.webp", Buffer.from("d"))).toBe("https://cdn.example.com/x.webp");
  });

  test("uses src when the response has no publicUrl (AC-6)", async () => {
    const server = startFakeServer(() => Response.json([{ src: "/file/y.webp" }]));
    servers.push(server);
    expect(await uploadFile(cfgFor(server.url), "y.webp", Buffer.from("d"))).toBe(`${server.url}/file/y.webp`);
  });

  test("an HTTP error shows the status and the response text, never the token (AC-8)", async () => {
    const server = startFakeServer(
      () => new Response(`boom: bad request with ${TOKEN} inside`, { status: 500 }),
    );
    servers.push(server);
    let message = "";
    try {
      await uploadFile(cfgFor(server.url), "z.webp", Buffer.from("d"));
    } catch (error) {
      message = (error as Error).message;
    }
    expect(message).toContain("500");
    expect(message).toContain("boom: bad request");
    expect(message).not.toContain(TOKEN);
  });

  test("a URL that holds the token is refused with a fixed message (AC-8)", async () => {
    for (const bad of [
      { publicUrl: `https://cdn.example.com/x.webp?t=${TOKEN}` },
      { src: `/file/x.webp?access_token=${encodeURIComponent(TOKEN)}` },
    ]) {
      const server = startFakeServer(() => Response.json([bad]));
      servers.push(server);
      let message = "";
      try {
        await uploadFile(cfgFor(server.url), "x.webp", Buffer.from("d"));
      } catch (error) {
        message = (error as Error).message;
      }
      expect(message).toContain("holds the API token");
      expect(message).not.toContain(TOKEN);
    }
  });

  test("a malformed URL that echoes the token gives a fixed message (AC-8)", async () => {
    const server = startFakeServer(() => Response.json([{ src: `//host:${TOKEN}/x.webp` }]));
    servers.push(server);
    let message = "";
    try {
      await uploadFile(cfgFor(server.url), "m.webp", Buffer.from("d"));
    } catch (error) {
      message = (error as Error).message;
    }
    expect(message).toContain("not valid");
    expect(message).not.toContain(TOKEN);
  });

  test("a response with no URL is an error (AC-6)", async () => {
    const server = startFakeServer(() => Response.json([{}]));
    servers.push(server);
    await expect(uploadFile(cfgFor(server.url), "n.webp", Buffer.from("d"))).rejects.toThrow(/no publicUrl or src/);
  });
});
