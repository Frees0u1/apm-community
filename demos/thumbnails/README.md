# thumbnails

Make WebP thumbnails of an image, upload them to an image host and get a Markdown snippet. Paste the snippet in docs, issues, PRs or blog posts. Use the CLI or the local drag-and-drop web page.

The demo takes one PNG, JPEG or WebP image. It makes:

- lossy WebP thumbnails (quality 80) at 320, 640 and 1280 px wide. A width that is not smaller than the input width is skipped. No thumbnail is larger than the input.
- one lossless WebP at the original size.

EXIF orientation is applied first. No output file has metadata. Only the first frame of an animated input is used.

Stack: TypeScript on [Bun](https://bun.sh), [sharp](https://sharp.pixelplumbing.com).

The host must be a [CloudFlare-ImgBed](https://github.com/MarSeventh/CloudFlare-ImgBed) server. Each upload is `POST {IMGBED_BASE_URL}/upload?uploadChannel=…&uploadFolder=…&returnFormat=full` with a Bearer token and one multipart `file` field. The demo uses `publicUrl` from the response when it is there, and `src` when it is not.

## Set up

1. Install Bun.
2. Install the packages:

   ```sh
   bun install --cwd demos/thumbnails --frozen-lockfile
   ```

3. Make an API token. Open the admin panel of your image host. Make a token with the `upload` permission.
4. Copy `.env.example` to `.env` in this folder. Fill in the values:

   | Variable | Meaning | Default |
   |---|---|---|
   | `IMGBED_BASE_URL` | Base URL of the image host | none, required |
   | `IMGBED_API_TOKEN` | The API token | none, required |
   | `IMGBED_CHANNEL` | Upload channel | `cfr2` |
   | `IMGBED_UPLOAD_FOLDER` | Folder on the host | `thumbnails` |

   A value in the process environment wins over a value in `.env`. Git ignores `.env`. Never commit it.

### Move from the old name

This demo was named `pr-shots` before. Two things change by hand:

- Git ignores `.env`, so it does not move with the folder. Move `demos/pr-shots/.env` to `demos/thumbnails/.env`.
- The default upload folder changed from `pr-shots` to `thumbnails`. To keep the old folder, set `IMGBED_UPLOAD_FOLDER=pr-shots` in `.env`.

## Use the CLI

Print the Markdown snippet. It shows the largest thumbnail and links to the lossless file:

```sh
bun run demos/thumbnails/src/cli.ts path/to/image.png
```

Print the URL, width, height and byte size of each uploaded file as JSON:

```sh
bun run demos/thumbnails/src/cli.ts path/to/image.png --json
```

Run these commands from the repository root. A relative image path starts at your current folder. The demo reads `demos/thumbnails/.env` whatever the current folder is.

An input of another type, a missing variable or an upload error prints a message on stderr and gives a non-zero exit code. No message contains the token.

## Use the web page

Start the local server:

```sh
bun run --cwd demos/thumbnails start
```

Open `http://127.0.0.1:8790` in a browser. The server binds only to the IPv4 loopback interface (`127.0.0.1`) on port `8790`.

Drop one PNG, JPEG or WebP image on the page, or choose a file. The page uploads the thumbnails and the lossless WebP, shows each file's URL, width, height and byte size, and shows the Markdown snippet. Use the copy buttons to copy any URL or the Markdown.

The result shows a preview image next to the file list. The preview is the widest thumbnail. If the image is too small for any thumbnail, the preview is the lossless WebP.

An invalid file type or an upload error shows a message on the page. No response or server log contains the token.

## Run the tests and the checks

```sh
bun install --cwd demos/thumbnails --frozen-lockfile
bun run --cwd demos/thumbnails typecheck
bun run --cwd demos/thumbnails test
```

The tests use a fake upload server on a local port. No test calls a real image host. The tests do not read your `.env`.

### Browser check

Install Bun and uv. Run these commands from the repository root.

```sh
bun install --cwd demos/thumbnails --frozen-lockfile
uv sync --all-packages
uv run playwright install chromium
uv run thumbnails-e2e
```

The check uses a local upload server. It saves 20 screenshots and a step summary in `demos/thumbnails/e2e-out/`.
Use `--headed` to show Chromium. Use `--out DIR` to select a different output directory.

## Files

| File | Job |
|---|---|
| `src/config.ts` | Reads the environment and `.env` |
| `src/process.ts` | Makes the WebP files |
| `src/upload.ts` | Uploads one file |
| `src/markdown.ts` | Makes the Markdown snippet |
| `src/cli.ts` | The command line |
| `src/server.ts` | Local loopback HTTP server (`GET /`, `POST /api/shots`) |
| `public/index.html` | Drag-and-drop web page |
