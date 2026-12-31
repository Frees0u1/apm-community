# design-draft-host

A Go demo that keeps design drafts and their revisions on disk. This first step has the storage package only. It has no server yet.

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

The store empties `<data>/tmp/` when it opens. The `.gitignore` of this demo ignores `data/`. The later binary reads the folder from the `DDH_DATA_DIR` variable.

## Run the tests

```
go -C demos/design-draft-host vet ./...
go -C demos/design-draft-host test ./...
```

Every test uses a temporary folder. No test uses `data/`.
