# pr-shots

Make WebP thumbnails of a screenshot, upload them to an image host and print a Markdown snippet for a PR.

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
   bun install --cwd demos/pr-shots --frozen-lockfile
   ```

3. Make an API token. Open the admin panel of your image host. Make a token with the `upload` permission.
4. Copy `.env.example` to `.env` in this folder. Fill in the values:

   | Variable | Meaning | Default |
   |---|---|---|
   | `IMGBED_BASE_URL` | Base URL of the image host | none, required |
   | `IMGBED_API_TOKEN` | The API token | none, required |
   | `IMGBED_CHANNEL` | Upload channel | `cfr2` |
   | `IMGBED_UPLOAD_FOLDER` | Folder on the host | `pr-shots` |

   A value in the process environment wins over a value in `.env`. Git ignores `.env`. Never commit it.

## Use the CLI

Print the Markdown snippet. It shows the largest thumbnail and links to the lossless file:

```sh
bun run demos/pr-shots/src/cli.ts path/to/screenshot.png
```

Print the URL, width, height and byte size of each uploaded file as JSON:

```sh
bun run demos/pr-shots/src/cli.ts path/to/screenshot.png --json
```

Run these commands from the repository root. A relative image path starts at your current folder. The demo reads `demos/pr-shots/.env` whatever the current folder is.

An input of another type, a missing variable or an upload error prints a message on stderr and gives a non-zero exit code. No message contains the token.

## Run the tests and the checks

```sh
bun install --cwd demos/pr-shots --frozen-lockfile
bun run --cwd demos/pr-shots typecheck
bun run --cwd demos/pr-shots test
```

The tests use a fake upload server on a local port. No test calls a real image host. The tests do not read your `.env`.

## Files

| File | Job |
|---|---|
| `src/config.ts` | Reads the environment and `.env` |
| `src/process.ts` | Makes the WebP files |
| `src/upload.ts` | Uploads one file |
| `src/markdown.ts` | Makes the Markdown snippet |
| `src/cli.ts` | The command line |
