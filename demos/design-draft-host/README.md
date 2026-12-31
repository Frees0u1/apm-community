# design-draft-host

A Go demo that keeps design drafts and their revisions on disk. The service has two listeners. The admin listener has a REST API and a drag-and-drop page. The view listener is read-only. It has a gallery, the files of each revision, a frame preview and a side-by-side view of two revisions.

## What it does

- A draft has a slug, a title and a list of revisions.
- A revision never changes after the store writes it.
- The store accepts five kinds of source: a folder, a zip, a tar.gz, one file and a list of in-memory files.
- Every source passes the same safety checks before the store keeps it. The checks refuse these inputs:
  - an absolute path, a `..` segment, a backslash or a control character
  - a symbolic link or another special file
  - a duplicate path (the comparison ignores case)
  - a file type that is not on the allowlist
  - a file whose real size differs from its header
  - a text file with a private key header
  - an input over the limits: 2000 files, 20 MiB per file and 50 MiB per revision
  - a tar.gz with more than 100 MiB of decompressed data. This count includes the hidden and `__MACOSX` entries that the store skips.
  - a source with more than 20000 entries (10 times the file limit). This count also includes the skipped entries.
- The store skips hidden entries and `__MACOSX`. It removes one top folder when all files sit in it.
- A path policy decides if a local source path is allowed. The real path, after symbolic links, must be inside an allowed root. The data folder is never allowed. The policy also refuses a folder that holds the data folder. It compares the folders by file identity, so a path with a different letter case is refused on a case-insensitive file system.

## Data folder

The store writes under one data folder:

```
<data>/drafts/<slug>/draft.json
<data>/drafts/<slug>/r<N>/
<data>/tmp/
```

The store empties `<data>/tmp/` when it opens. The `.gitignore` of this demo ignores `data/`. The server reads the folder from the `DDH_DATA_DIR` variable.

The server also keeps the admin token in `<data>/token`.

## Start the service

```
go -C demos/design-draft-host run ./cmd/server
```

Then open `http://127.0.0.1:8791/` in a browser. The page lists the drafts. Create a draft, then drop a zip, a tar.gz, one file or a folder on it. The page has the same actions as the API: edit, archive, delete a draft and delete a revision.

| Variable | Default | Use |
|---|---|---|
| `DDH_DATA_DIR` | `data` | The data folder |
| `DDH_ADMIN_ADDR` | `127.0.0.1:8791` | The admin listener |
| `DDH_VIEW_ADDR` | `127.0.0.1:8792` | The view listener |
| `DDH_ROOTS` | the repository root and its `.worktrees` folder | The folders that `push_revision` may read. Separate them with the path list separator (`:` on macOS and Linux). Each folder must be an absolute path. |

Both addresses must be `127.0.0.1` with a port. The server stops at start when an address has another host, a host name, IPv6 or no port.

Without `DDH_ROOTS`, the server walks up from its working folder to the first folder that has a `.git` entry. That folder and its `.worktrees` folder are the roots. If the walk finds no such folder, the server has no root. It logs a warning at start and `push_revision` refuses every `path`. The data folder is never a source, also when it is inside a root.

## Admin API

The admin listener has these routes. A JSON body is limited to 64 KiB. An error response is `{"error": "<text>"}`.

| Route | Use |
|---|---|
| `GET /` | The admin page. This is the only response that holds the token. |
| `GET /api/drafts` | List the drafts. |
| `POST /api/drafts` | Create a draft. Body: `slug`, `title`, `pr`, `issue`. Answer: 201. |
| `GET /api/drafts/{slug}` | Get one draft. |
| `PATCH /api/drafts/{slug}` | Change `title`, `pr`, `issue` or `status` (`active` or `archived`). |
| `DELETE /api/drafts/{slug}` | Delete a draft with its revisions. Answer: 204. |
| `POST /api/drafts/{slug}/revisions` | Upload a revision. Answer: 201. |
| `DELETE /api/drafts/{slug}/revisions/{n}` | Delete one revision. Answer: 204. |

An upload is `multipart/form-data`. The part field `files` holds the files. The text fields `note` and `commit` are optional.

- One part named `*.zip` is a zip archive.
- One part named `*.tar.gz` or `*.tgz` is a gzip-compressed tar archive.
- One part with a plain name is one file.
- Several parts, or a part name with a `/`, are a folder. Each part name is the relative path.

The server maps errors to status codes: 400 for an invalid slug, status, archive or file, 404 for a missing draft or revision, 409 for a draft that exists, and 413 for a body or a revision over the limit.

## Safety checks

The admin listener runs three checks on every route. The path `/mcp` skips the third check (see "MCP endpoint"):

1. The `Host` header must be `127.0.0.1` or `localhost` with the port of the listener. For port 80, the port may be absent, as browsers send it. Other values get 403. This stops DNS rebinding.
2. `http.NewCrossOriginProtection` refuses a cross-origin write.
3. Each write (`POST`, `PATCH`, `DELETE`) needs the header `X-DDH-Token`. The server compares it in constant time. A missing or wrong token gets 403.

At first start, the server creates the token in `<data>/token` with mode 0600. Later starts read the file. The server refuses a token file that has a wider mode or that does not hold 64 lowercase hex characters. To make a new token, delete the file. The token is in the `<meta name="ddh-token">` tag of the admin page. No API response, no error response and no log line holds it.

## MCP endpoint

The admin listener also serves an MCP endpoint at `http://127.0.0.1:8791/mcp`. It uses the streamable HTTP transport of the official Go SDK. An agent in any worktree can manage drafts through it. The agent needs no token.

The repository root has a `.mcp.json` file that registers the endpoint as the server `design-draft-host`.

### Why `/mcp` needs no token

A local process can already reach the loopback listener, so the token only guards against a browser. Three checks guard `/mcp` against a browser instead:

1. The `Host` check of the admin listener. A `Host` that is not a loopback name with the port of the listener gets 403.
2. `http.NewCrossOriginProtection`. A cross-site browser write gets 403.
3. The DNS-rebinding protection of the SDK, which stays on.

Only the path `/mcp` skips the token. Every other admin route keeps the token check. A long-lived GET stream can end at the idle timeout of the listener (2 minutes). The SDK client then connects again.

### Tools

A tool error is a tool result with `isError` set and a clear message. It is not a protocol error. An error that the server did not expect gets the fixed text `internal error`, and the server logs the detail.

| Tool | Use | Hint |
|---|---|---|
| `list_drafts` | List the drafts. Filter by `pr`, `issue` or `status`. | read-only |
| `get_draft` | Get one draft and its revisions. | read-only |
| `create_draft` | Create a draft with `slug`, `title`, `pr` and `issue`. The default slug is `pr-<n>`. | additive |
| `update_draft` | Change `title`, `pr`, `issue` or `status`. | additive |
| `push_revision` | Add a revision from `path` or from inline `files`. Return the reference `<slug>/r<N>` and the local view URL. | additive |
| `get_revision` | Get the metadata and the file list of one revision. | read-only |
| `read_file` | Read one text file of a revision. The limit is 256 KiB, and `max_bytes` can lower it. A larger file gives a tool error. | read-only |
| `delete_revision` | Delete one revision. It needs `confirm: true`. | destructive |
| `delete_draft` | Delete a draft and all its revisions. It needs `confirm: true`. | destructive |

`push_revision` takes exactly one source:

- `path`: an absolute path of a folder, a `.zip`, a `.tar.gz` or `.tgz` archive, or one file. The path policy checks it first. A relative path, a path outside the roots, a link that leaves a root and the data folder are refused.
- `files`: a list of entries. Each entry has a `name` and one of `text` (UTF-8) or `base64`.

The tool also takes the optional values `note` and `commit`.

### Use the tools as a design agent

1. Build the prototype in `.apm/tmp/proto/` of your worktree.
2. Call `create_draft` with the PR number if the draft does not exist yet.
3. Call `push_revision` with the absolute path of `.apm/tmp/proto/`.
4. Write `Prototype: design-draft-host <slug>/r<N>` in the PR body. Use the reference that the tool returned.
5. Never write the view URL in the PR body or in a comment.

### Allow list for workers

Allow these seven tools for a worker:

```
mcp__design-draft-host__list_drafts
mcp__design-draft-host__get_draft
mcp__design-draft-host__create_draft
mcp__design-draft-host__update_draft
mcp__design-draft-host__push_revision
mcp__design-draft-host__get_revision
mcp__design-draft-host__read_file
```

Keep `delete_revision` and `delete_draft` off the allow list by default. Each one asks for approval at each call. Both tools also do nothing without `confirm: true`.

## View listener

Open `http://127.0.0.1:8792/` in a browser. The gallery groups the drafts by PR, then by issue, then the drafts with neither. A filter selects `active`, `archived` or all drafts. Each draft lists its revisions with the number, date, note, commit, entry file, file count and size. Each revision has a Preview link and a link to compare it with the revision before it.

The view listener accepts only `GET` and `HEAD`. Any other method gets 404 or 405.

| Route | Use |
|---|---|
| `GET /` | The gallery page. |
| `GET /api/drafts` | The drafts and their revisions, as JSON. The gallery reads it. |
| `GET /d/{slug}/` | Answers 302 to the newest revision, `/d/{slug}/r{N}/`, with `Cache-Control: no-store`. |
| `GET /d/{slug}/r{N}/` | The entry file of revision N. |
| `GET /d/{slug}/r{N}/{path}` | One file of revision N. |
| `GET /p/{slug}/r{N}/` | The preview page: one revision in a frame, with a switch between 1280 px and 390 px. |
| `GET /compare/{slug}/?a={N}&b={M}` | The compare page: two revisions side by side, with the same width switch. Without `a` and `b`, it shows the newest revision and the one before it. |

The `/d/{slug}/` route redirects, and does not serve the entry page itself. The relative links of a prototype then resolve inside `r{N}/`, and a file name cannot clash with the `r{N}` segment.

### Safety checks

- A request path with a `.` or `..` segment, an empty inner segment, an encoded dot (`%2e`), an encoded slash or backslash, or a NUL byte gets 404 before any file system access. The 404 comes directly, not as a redirect to a cleaned path.
- The server opens a file only through an `os.Root` at the revision folder. A symbolic link out of the folder fails to open.
- A folder path inside a revision gets 404. The server never lists a folder.
- The view code gets only the store. It never gets the admin token or the data folder path, and it never writes. No response holds the token.
- Every response has `X-Content-Type-Options: nosniff` and `Referrer-Policy: no-referrer`. The type comes from the file extension (the extensions that the store accepts). Other names get `application/octet-stream`.
- The gallery, preview and compare pages have `Content-Security-Policy: default-src 'self'; base-uri 'none'; form-action 'none'`.
- A prototype is arbitrary HTML and JavaScript. The preview and compare pages show it in `<iframe sandbox="allow-scripts">` with no `allow-same-origin`. Each file response also has `Content-Security-Policy: sandbox allow-scripts`, so a file that opens in its own tab runs in an opaque origin too. A file response sends `Access-Control-Allow-Origin: *` only when the browser sets `Sec-Fetch-Dest` to `font`, `script` or `style`, so a sandboxed page can load its fonts and module scripts. A `fetch()` from any page gets no such header, so a web page of another site cannot read an HTML or JSON file. For the same reason, a prototype cannot `fetch()` its own JSON files. File responses have no `frame-ancestors`, so the preview can frame them.

### No Host check

The view listener does not check the `Host` header. A later step serves this listener under a tailnet name with `tailscale serve`, so the name is not known here. The listener holds no secret and has no write route, so DNS rebinding gives an attacker only what any visitor can read. The admin listener keeps its Host check.

## Run the tests

```
go -C demos/design-draft-host vet ./...
go -C demos/design-draft-host test ./...
```

Every test uses a temporary folder. No test uses `data/`.
