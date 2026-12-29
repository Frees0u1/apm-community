import { readFileSync } from "node:fs";
import { basename, extname } from "node:path";
import { DEFAULT_DOTENV, loadConfig } from "./config.ts";
import { toMarkdown, type Uploaded } from "./markdown.ts";
import { processImage } from "./process.ts";
import { uploadFile } from "./upload.ts";

export interface CliResult {
  code: number;
  stdout: string;
  stderr: string;
}

export async function run(
  argv: string[],
  env: Record<string, string | undefined>,
  dotenvPath: string = DEFAULT_DOTENV,
): Promise<CliResult> {
  const json = argv.includes("--json");
  const files = argv.filter((arg) => !arg.startsWith("--"));
  if (files.length !== 1) {
    return { code: 2, stdout: "", stderr: "Usage: bun run cli <image> [--json]\n" };
  }
  const path = files[0] as string;
  try {
    const cfg = loadConfig(env, dotenvPath);
    let input: Buffer;
    try {
      input = readFileSync(path);
    } catch {
      throw new Error(`Cannot read the file: ${path}`);
    }
    const stem = basename(path, extname(path)) || "image";
    const processed = await processImage(input, stem);
    const upload = async (o: { name: string; buffer: Buffer; width: number; height: number; bytes: number }): Promise<Uploaded> => ({
      name: o.name,
      url: await uploadFile(cfg, o.name, o.buffer),
      width: o.width,
      height: o.height,
      bytes: o.bytes,
    });
    const thumbnails: Uploaded[] = [];
    for (const t of processed.thumbnails) thumbnails.push(await upload(t));
    const lossless = await upload(processed.lossless);
    const out = json
      ? `${JSON.stringify([...thumbnails, lossless], null, 2)}\n`
      : `${toMarkdown(stem, thumbnails, lossless)}\n`;
    return { code: 0, stdout: out, stderr: "" };
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error);
    return { code: 1, stdout: "", stderr: `Error: ${message}\n` };
  }
}

if (import.meta.main) {
  // THUMBNAILS_DOTENV points at another dotenv file. The tests use it so a real .env never reaches them.
  const result = await run(process.argv.slice(2), process.env, process.env.THUMBNAILS_DOTENV || DEFAULT_DOTENV);
  process.stdout.write(result.stdout);
  process.stderr.write(result.stderr);
  process.exit(result.code);
}
