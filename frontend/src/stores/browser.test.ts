import { beforeEach, describe, expect, it, vi } from "vitest";
import { createPinia, setActivePinia } from "pinia";
import type { ListResult } from "../../bindings/b2desktop/internal/b2client/models";

const listObjectsMock = vi.fn<
  (bucket: string, prefix: string, cursor: string, limit: number) => Promise<ListResult>
>();

vi.mock("../../bindings/b2desktop/internal/b2svc/fileservice", () => ({
  ListObjects: (...args: [string, string, string, number]) => listObjectsMock(...args),
}));

import { useBrowserStore } from "./browser";

describe("useBrowserStore", () => {
  beforeEach(() => {
    setActivePinia(createPinia());
    listObjectsMock.mockReset();
  });

  it("appends pages via loadMore and filters client-side without extra B2 calls", async () => {
    listObjectsMock
      .mockResolvedValueOnce({
        items: [
          { name: "sub/", fileId: "", contentType: "", size: 0, uploadTimestamp: 0, isFolder: true },
          { name: "a.png", fileId: "f1", contentType: "image/png", size: 10, uploadTimestamp: 1, isFolder: false },
        ],
        nextCursor: "cursor-2",
      })
      .mockResolvedValueOnce({
        items: [
          { name: "b.pdf", fileId: "f2", contentType: "application/pdf", size: 20, uploadTimestamp: 2, isFolder: false },
        ],
        nextCursor: "",
      });

    const store = useBrowserStore();
    await store.loadPrefix("my-bucket", "");
    expect(store.items).toHaveLength(2);
    expect(store.hasMore).toBe(true);
    expect(store.totalFileCount).toBe(1);

    // Filter to PDF on page 1 -> 0 matching files, still hasMore, no network call.
    store.setFilter("PDF");
    expect(store.matchingFileCount).toBe(0);
    expect(store.filteredItems).toHaveLength(1); // folder retained
    expect(listObjectsMock).toHaveBeenCalledTimes(1);

    // Load More appends page 2 -> now 1 PDF matches.
    await store.loadMore();
    expect(listObjectsMock).toHaveBeenCalledTimes(2);
    expect(listObjectsMock).toHaveBeenLastCalledWith("my-bucket", "", "cursor-2", 200);
    expect(store.totalFileCount).toBe(2);
    expect(store.matchingFileCount).toBe(1);
    expect(store.hasMore).toBe(false);
  });

  it("resets items and cursor on prefix change", async () => {
    listObjectsMock
      .mockResolvedValueOnce({
        items: [
          { name: "root.txt", fileId: "f1", contentType: "text/plain", size: 5, uploadTimestamp: 1, isFolder: false },
        ],
        nextCursor: "c1",
      })
      .mockResolvedValueOnce({
        items: [
          { name: "docs/a.pdf", fileId: "f2", contentType: "application/pdf", size: 9, uploadTimestamp: 2, isFolder: false },
        ],
        nextCursor: "",
      });

    const store = useBrowserStore();
    await store.loadPrefix("my-bucket", "");
    expect(store.items).toHaveLength(1);

    await store.loadPrefix("my-bucket", "docs/");
    expect(store.prefix).toBe("docs/");
    expect(store.items).toHaveLength(1);
    expect(store.items[0].name).toBe("docs/a.pdf");
    expect(store.nextCursor).toBe("");
  });
});
