import { beforeEach, describe, expect, it, vi } from "vitest";
import { createPinia, setActivePinia } from "pinia";
import type { EditSessionDTO } from "../../bindings/b2desktop/internal/b2svc/models";

const reuploadMock = vi.fn<(id: string, force: boolean) => Promise<EditSessionDTO>>();
const closeMock = vi.fn<(id: string) => Promise<void>>();

vi.mock("@wailsio/runtime", () => ({
  Events: { On: vi.fn() },
}));

vi.mock("../../bindings/b2desktop/internal/b2svc/editservice", () => ({
  OpenForEdit: vi.fn(),
  ReuploadEdited: (id: string, force: boolean) => reuploadMock(id, force),
  CloseEditSession: (id: string) => closeMock(id),
}));

import { useEditsStore } from "./edits";

function makeSession(overrides: Partial<EditSessionDTO>): EditSessionDTO {
  return {
    id: "e-1",
    accountId: "a-1",
    bucket: "docs",
    objectKey: "notes.md",
    originalFileId: "fid-1",
    originalSha1: "aaa",
    currentSha1: "aaa",
    localPath: "/tmp/notes.md",
    dirty: false,
    status: "editing",
    error: "",
    ...overrides,
  };
}

describe("useEditsStore", () => {
  beforeEach(() => {
    setActivePinia(createPinia());
    reuploadMock.mockReset();
    closeMock.mockReset();
  });

  it("tracks dirty edit sessions and clears them on sync or close", async () => {
    const store = useEditsStore();
    store.applyUpdate(makeSession({ id: "e-1", dirty: false, status: "editing" }));
    expect(store.dirtySessions).toHaveLength(0);

    store.applyUpdate(makeSession({ id: "e-1", dirty: true, status: "modified", currentSha1: "bbb" }));
    expect(store.dirtySessions).toHaveLength(1);

    reuploadMock.mockResolvedValueOnce(
      makeSession({ id: "e-1", dirty: false, status: "synced", originalSha1: "bbb", currentSha1: "bbb" }),
    );
    await store.reupload("e-1", false);
    expect(reuploadMock).toHaveBeenCalledWith("e-1", false);
    expect(store.dirtySessions).toHaveLength(0);

    store.applyUpdate(makeSession({ id: "e-1", status: "closed" }));
    expect(store.sessions).toHaveLength(0);
  });
});
