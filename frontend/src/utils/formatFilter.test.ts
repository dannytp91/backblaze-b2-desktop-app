import { describe, expect, it } from "vitest";
import type { ObjectItem } from "../../bindings/b2desktop/internal/b2client/models";
import { filterObjectsByFormat } from "./formatFilter";

function makeItem(overrides: Partial<ObjectItem>): ObjectItem {
  return {
    name: "file.bin",
    fileId: "fid-1",
    contentType: "application/octet-stream",
    size: 100,
    uploadTimestamp: 0,
    isFolder: false,
    ...overrides,
  };
}

describe("filterObjectsByFormat", () => {
  const sample: ObjectItem[] = [
    makeItem({ name: "docs/", isFolder: true, fileId: "", contentType: "" }),
    makeItem({ name: "Report.PDF", contentType: "application/octet-stream" }),
    makeItem({ name: "no-ext-pdf", contentType: "application/pdf" }),
    makeItem({ name: "photo.HEIC", contentType: "application/octet-stream" }),
    makeItem({ name: "raw-img", contentType: "image/webp" }),
    makeItem({ name: "clip.MP4", contentType: "application/octet-stream" }),
    makeItem({ name: "stream", contentType: "video/quicktime" }),
    makeItem({ name: "notes.MD", contentType: "application/octet-stream" }),
    makeItem({
      name: "sheet-no-ext",
      contentType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
    }),
    makeItem({ name: "archive.zip", contentType: "application/zip" }),
  ];

  it("returns all items for All", () => {
    expect(filterObjectsByFormat(sample, "All")).toHaveLength(sample.length);
  });

  it("retains folders across every category", () => {
    for (const cat of ["PDF", "Images", "Videos", "Documents"] as const) {
      const res = filterObjectsByFormat(sample, cat);
      expect(res.some((i) => i.isFolder && i.name === "docs/")).toBe(true);
    }
  });

  it("matches PDF by mixed-case extension and MIME fallback", () => {
    const names = filterObjectsByFormat(sample, "PDF").map((i) => i.name);
    expect(names).toEqual(["docs/", "Report.PDF", "no-ext-pdf"]);
  });

  it("matches Images by mixed-case extension and image/* MIME fallback", () => {
    const names = filterObjectsByFormat(sample, "Images").map((i) => i.name);
    expect(names).toEqual(["docs/", "photo.HEIC", "raw-img"]);
  });

  it("matches Videos by mixed-case extension and video/* MIME fallback", () => {
    const names = filterObjectsByFormat(sample, "Videos").map((i) => i.name);
    expect(names).toEqual(["docs/", "clip.MP4", "stream"]);
  });

  it("matches Documents by extension and MIME fallback", () => {
    const names = filterObjectsByFormat(sample, "Documents").map((i) => i.name);
    expect(names).toEqual(["docs/", "notes.MD", "sheet-no-ext"]);
  });
});
