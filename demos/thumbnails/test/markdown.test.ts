import { describe, expect, test } from "bun:test";
import { toMarkdown, type Uploaded } from "../src/markdown.ts";

const item = (name: string, width: number): Uploaded => ({
  name,
  url: `https://h.test/${name}`,
  width,
  height: width / 2,
  bytes: 1,
});

describe("toMarkdown", () => {
  test("shows the largest thumbnail linked to the lossless file (AC-9)", () => {
    const md = toMarkdown("shot", [item("t320", 320), item("t1280", 1280), item("t640", 640)], item("full", 2000));
    expect(md).toBe("[![shot](https://h.test/t1280)](https://h.test/full)");
  });

  test("shows the lossless file when there is no thumbnail (AC-9)", () => {
    expect(toMarkdown("shot", [], item("full", 200))).toBe("[![shot](https://h.test/full)](https://h.test/full)");
  });
});
