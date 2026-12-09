import { defineStore } from "pinia";
import { ref } from "vue";
import { Events } from "@wailsio/runtime";
import * as TransferService from "../../bindings/b2desktop/internal/b2svc/transferservice";
import type { TransferDTO } from "../../bindings/b2desktop/internal/b2svc/models";

const TERMINAL_STATUSES = new Set(["completed", "canceled", "failed"]);

export const useTransfersStore = defineStore("transfers", () => {
  const activeTransfers = ref<TransferDTO[]>([]);
  const historyTransfers = ref<TransferDTO[]>([]);
  const loading = ref(false);
  const error = ref("");
  let subscribed = false;

  function applyUpdate(dto: TransferDTO) {
    if (TERMINAL_STATUSES.has(dto.status)) {
      activeTransfers.value = activeTransfers.value.filter((t) => t.id !== dto.id);
      const idx = historyTransfers.value.findIndex((t) => t.id === dto.id);
      if (idx >= 0) {
        historyTransfers.value.splice(idx, 1, dto);
      } else {
        historyTransfers.value = [dto, ...historyTransfers.value];
      }
      return;
    }

    const idx = activeTransfers.value.findIndex((t) => t.id === dto.id);
    if (idx >= 0) {
      activeTransfers.value.splice(idx, 1, dto);
    } else {
      activeTransfers.value = [dto, ...activeTransfers.value];
    }
  }

  function subscribe() {
    if (subscribed) return;
    subscribed = true;
    Events.On("transfer:updated", (ev: { data?: TransferDTO }) => {
      if (ev?.data) {
        applyUpdate(ev.data);
      }
    });
  }

  async function loadHistory(accountId = "") {
    loading.value = true;
    error.value = "";
    try {
      const rows = (await TransferService.ListTransfers(accountId)) ?? [];
      activeTransfers.value = rows.filter((t) => !TERMINAL_STATUSES.has(t.status));
      historyTransfers.value = rows.filter((t) => TERMINAL_STATUSES.has(t.status));
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err);
    } finally {
      loading.value = false;
    }
  }

  async function enqueueUpload(bucket: string, key: string, localPath: string) {
    subscribe();
    const dto = await TransferService.EnqueueUpload(bucket, key, localPath);
    applyUpdate(dto);
    return dto;
  }

  async function enqueueDownload(bucket: string, key: string, destPath: string) {
    subscribe();
    const dto = await TransferService.EnqueueDownload(bucket, key, destPath);
    applyUpdate(dto);
    return dto;
  }

  async function cancelTransfer(id: string) {
    await TransferService.CancelTransfer(id);
  }

  return {
    activeTransfers,
    historyTransfers,
    loading,
    error,
    subscribe,
    applyUpdate,
    loadHistory,
    enqueueUpload,
    enqueueDownload,
    cancelTransfer,
  };
});
