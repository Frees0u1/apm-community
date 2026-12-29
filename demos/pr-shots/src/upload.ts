import type { Config } from "./config.ts";

export type FetchImpl = (input: string, init?: RequestInit) => Promise<Response>;

interface UploadItem {
  src?: string;
  publicUrl?: string;
}

function resolveUrl(baseUrl: string, value: string): string {
  return /^https?:\/\//i.test(value) ? value : new URL(value, `${baseUrl}/`).toString();
}

/** Upload one file and return its URL. publicUrl wins over src. */
export async function uploadFile(
  cfg: Config,
  name: string,
  buf: Buffer,
  fetchImpl: FetchImpl = fetch,
): Promise<string> {
  const query = new URLSearchParams({
    uploadChannel: cfg.channel,
    uploadFolder: cfg.folder,
    returnFormat: "full",
  });
  const form = new FormData();
  form.append("file", new Blob([new Uint8Array(buf)], { type: "image/webp" }), name);

  const response = await fetchImpl(`${cfg.baseUrl}/upload?${query.toString()}`, {
    method: "POST",
    headers: { Authorization: `Bearer ${cfg.token}` },
    body: form,
  });
  const text = await response.text();
  if (!response.ok) {
    throw new Error(`Upload of ${name} failed: HTTP ${response.status} ${redact(text, cfg.token)}`);
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    throw new Error(`Upload of ${name} failed: the response is not JSON: ${redact(text, cfg.token)}`);
  }
  const first = Array.isArray(parsed) ? (parsed[0] as UploadItem | undefined) : undefined;
  const value = first?.publicUrl || first?.src;
  if (!value) {
    throw new Error(`Upload of ${name} failed: the response has no publicUrl or src: ${redact(text, cfg.token)}`);
  }
  // The messages below are fixed on purpose: the response value can hold the token.
  if (typeof value !== "string") {
    throw new Error(`Upload of ${name} failed: the URL in the response is not a string.`);
  }
  let url: string;
  try {
    url = resolveUrl(cfg.baseUrl, value);
  } catch {
    throw new Error(`Upload of ${name} failed: the URL in the response is not valid.`);
  }
  if (holdsToken(value, cfg.token) || holdsToken(url, cfg.token)) {
    throw new Error(`Upload of ${name} failed: the URL in the response holds the API token, so it is not used.`);
  }
  return url;
}

/** True when text has the token as is, URL-encoded or percent-decoded. */
function holdsToken(text: string, token: string): boolean {
  if (!token) return false;
  let decoded = text;
  try {
    decoded = decodeURIComponent(text);
  } catch {
    // A text that does not decode is checked as is.
  }
  return [text, decoded].some((t) => t.includes(token) || t.includes(encodeURIComponent(token)));
}

function redact(text: string, token: string): string {
  return token ? text.split(token).join("[redacted]") : text;
}
