import { beforeEach, describe, expect, it, vi } from "vitest";
import { createPinia, setActivePinia } from "pinia";
import type { TransferDTO } from "../../bindings/b2desktop/internal/b2svc/models";

const listTransfersMock = vi.fn<(accountId: string) => Promise<TransferDTO[]>>();
const cancelTransferMock = vi.fn<(id: string) => Promise<void>>();
const eventsOnMock = vi.fn();

vi.mock("@wailsio/runtime", () => ({
  Events: {
    On: (...args: unknown[]) => eventsOnMock(...args),
  },
}));

vi.mock("../../bindings/b2desktop/internal/b2svc/transferservice", () => ({
  ListTransfers: (accountId: string) => listTransfersMock(accountId),
  CancelTransfer: (id: string) => cancelTransferMock(id),
  EnqueueUpload: vi.fn(),
  EnqueueDownload: vi.fn(),
}));

import { useTransfersStore } from "./transfers";

function makeTransfer(overrides: Partial<TransferDTO>): TransferDTO {
  return {
    id: "t-1",
    accountId: "a-1",
    direction: "upload",
    bucket: "docs",
    key: "file.pdf",
    localPath: "/tmp/file.pdf",
    phase: "queued",
    status: "pending",
    bytesTransferred: 0,
    sizeBytes: 1000,
    error: "",
    startedAt: 100,
    finishedAt: 0,
    ...overrides,
  };
}

describe("useTransfersStore", () => {
  beforeEach(() => {
    setActivePinia(createPinia());
    listTransfersMock.mockReset();
    cancelTransferMock.mockReset();
    eventsOnMock.mockReset();
  });

  it("upserts active transfers and moves terminal transfers to history", () => {
    const store = useTransfersStore();

    store.applyUpdate(makeTransfer({ id: "t-1", status: "pending", phase: "queued" }));
    expect(store.activeTransfers).toHaveLength(1);
    expect(store.historyTransfers).toHaveLength(0);

    // Progress update replaces existing active entry.
    store.applyUpdate(
      makeTransfer({
        id: "t-1",
        status: "active",
        phase: "uploading",
        bytesTransferred: 500,
      }),
    );
    expect(store.activeTransfers).toHaveLength(1);
    expect(store.activeTransfers[0].bytesTransferred).toBe(500);
    expect(store.activeTransfers[0].phase).toBe("uploading");

    // Terminal state transitions item from active to history.
    store.applyUpdate(
      makeTransfer({
        id: "t-1",
        status: "completed",
        phase: "completed",
        bytesTransferred: 1000,
        finishedAt: 200,
      }),
    );
    expect(store.activeTransfers).toHaveLength(0);
    expect(store.historyTransfers).toHaveLength(1);
    expect(store.historyTransfers[0].status).toBe("completed");
  });

  it("delegates cancelTransfer to TransferService", async () => {
    cancelTransferMock.mockResolvedValueOnce(undefined);
    const store = useTransfersStore();

    await store.cancelTransfer("t-42");
    expect(cancelTransferMock).toHaveBeenCalledWith("t-42");
  });
});
