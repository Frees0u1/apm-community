import { afterAll, describe, expect, test } from "bun:test";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { loadConfig } from "../src/config.ts";

const dir = mkdtempSync(join(tmpdir(), "thumbnails-config-"));
afterAll(() => rmSync(dir, { recursive: true, force: true }));
const none = join(dir, "missing.env");

describe("loadConfig", () => {
  test("names a missing IMGBED_BASE_URL (AC-7)", () => {
    expect(() => loadConfig({ IMGBED_API_TOKEN: "t" }, none)).toThrow(/IMGBED_BASE_URL/);
  });

  test("names a missing IMGBED_API_TOKEN (AC-7)", () => {
    expect(() => loadConfig({ IMGBED_BASE_URL: "http://h.test" }, none)).toThrow(/IMGBED_API_TOKEN/);
  });

  test("uses the defaults cfr2 and thumbnails and trims a trailing slash (AC-5)", () => {
    const cfg = loadConfig({ IMGBED_BASE_URL: "http://h.test/", IMGBED_API_TOKEN: "t" }, none);
    expect(cfg).toEqual({ baseUrl: "http://h.test", token: "t", channel: "cfr2", folder: "thumbnails" });
  });

  test("reads the dotenv file, and the environment wins (AC-7)", () => {
    const file = join(dir, "a.env");
    writeFileSync(
      file,
      [
        "# a comment",
        "IMGBED_BASE_URL=http://file.test",
        'IMGBED_API_TOKEN="file-token"',
        "IMGBED_CHANNEL=chan-from-file",
        "",
      ].join("\n"),
    );
    const fromFile = loadConfig({}, file);
    expect(fromFile.baseUrl).toBe("http://file.test");
    expect(fromFile.token).toBe("file-token");
    expect(fromFile.channel).toBe("chan-from-file");
    const mixed = loadConfig({ IMGBED_API_TOKEN: "env-token", IMGBED_CHANNEL: "env-chan" }, file);
    expect(mixed.token).toBe("env-token");
    expect(mixed.channel).toBe("env-chan");
    expect(mixed.baseUrl).toBe("http://file.test");
  });
});
