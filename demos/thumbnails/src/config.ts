import { existsSync, readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

export interface Config {
  baseUrl: string;
  token: string;
  channel: string;
  folder: string;
}

export type Env = Record<string, string | undefined>;

/** The .env file of the demo folder, found from this module and not from the cwd. */
export const DEFAULT_DOTENV = fileURLToPath(new URL("../.env", import.meta.url));

export function parseDotenv(text: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const raw of text.split(/\r?\n/)) {
    const line = raw.trim();
    if (!line || line.startsWith("#")) continue;
    const eq = line.indexOf("=");
    if (eq < 1) continue;
    const key = line.slice(0, eq).trim();
    let value = line.slice(eq + 1).trim();
    if (
      value.length >= 2 &&
      ((value.startsWith('"') && value.endsWith('"')) ||
        (value.startsWith("'") && value.endsWith("'")))
    ) {
      value = value.slice(1, -1);
    }
    out[key] = value;
  }
  return out;
}

/** A value in env wins over a value in the dotenv file. An empty value counts as missing. */
export function loadConfig(env: Env, dotenvPath: string = DEFAULT_DOTENV): Config {
  const file = existsSync(dotenvPath) ? parseDotenv(readFileSync(dotenvPath, "utf8")) : {};
  const get = (key: string): string | undefined => {
    const fromEnv = env[key];
    if (fromEnv !== undefined && fromEnv !== "") return fromEnv;
    const fromFile = file[key];
    return fromFile !== undefined && fromFile !== "" ? fromFile : undefined;
  };
  const need = (key: string): string => {
    const value = get(key);
    if (value === undefined) throw new Error(`${key} is not set. Set it in the environment or in .env.`);
    return value;
  };
  return {
    baseUrl: need("IMGBED_BASE_URL").replace(/\/+$/, ""),
    token: need("IMGBED_API_TOKEN"),
    channel: get("IMGBED_CHANNEL") ?? "cfr2",
    folder: get("IMGBED_UPLOAD_FOLDER") ?? "thumbnails",
  };
}
