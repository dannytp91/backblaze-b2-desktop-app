<template>
  <n-space vertical :size="16">
    <n-space align="center" justify="space-between">
      <n-h2 style="margin: 0">Transfers</n-h2>
      <n-button size="small" :loading="transfersStore.loading" @click="refresh">
        Refresh History
      </n-button>
    </n-space>

    <n-alert v-if="transfersStore.error" type="error">{{ transfersStore.error }}</n-alert>

    <n-card title="Active Queue">
      <n-empty
        v-if="transfersStore.activeTransfers.length === 0"
        description="No active transfers."
      />
      <n-list v-else bordered>
        <n-list-item v-for="tr in transfersStore.activeTransfers" :key="tr.id">
          <template #suffix>
            <n-button size="small" type="error" secondary @click="onCancel(tr.id)">
              Cancel
            </n-button>
          </template>
          <n-space vertical :size="6" style="width: 100%">
            <n-space align="center">
              <n-tag size="small" :type="tr.direction === 'upload' ? 'info' : 'success'">
                {{ tr.direction }}
              </n-tag>
              <strong>{{ tr.bucket }}/{{ tr.key }}</strong>
              <n-tag size="small" type="warning">{{ tr.phase }}</n-tag>
            </n-space>
            <n-progress
              type="line"
              :percentage="percent(tr)"
              :processing="tr.status === 'active'"
              :indicator-placement="'inside'"
            />
            <n-text depth="3" style="font-size: 12px">
              {{ formatBytes(tr.bytesTransferred) }}
              <template v-if="tr.sizeBytes > 0"> / {{ formatBytes(tr.sizeBytes) }}</template>
            </n-text>
          </n-space>
        </n-list-item>
      </n-list>
    </n-card>

    <n-card title="Transfer History">
      <n-data-table
        :columns="historyColumns"
        :data="transfersStore.historyTransfers"
        :loading="transfersStore.loading"
        :row-key="(row: TransferDTO) => row.id"
        :bordered="true"
      />
    </n-card>
  </n-space>
</template>

<script setup lang="ts">
import { h, onMounted } from "vue";
import { NTag, useMessage, type DataTableColumns } from "naive-ui";
import type { TransferDTO } from "../../bindings/b2desktop/internal/b2svc/models";
import { useTransfersStore } from "../stores/transfers";
import { useAccountsStore } from "../stores/accounts";

const message = useMessage();
const transfersStore = useTransfersStore();
const accountsStore = useAccountsStore();

function formatBytes(bytes: number): string {
  if (!bytes) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const idx = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1);
  return `${(bytes / Math.pow(1024, idx)).toFixed(idx === 0 ? 0 : 1)} ${units[idx]}`;
}

function percent(tr: TransferDTO): number {
  if (tr.phase === "finalizing") return 99;
  if (!tr.sizeBytes || tr.sizeBytes <= 0) return 0;
  return Math.min(99, Math.round((tr.bytesTransferred / tr.sizeBytes) * 100));
}

function statusTagType(status: string): "success" | "warning" | "error" | "default" {
  switch (status) {
    case "completed":
      return "success";
    case "canceled":
      return "warning";
    case "failed":
      return "error";
    default:
      return "default";
  }
}

const historyColumns: DataTableColumns<TransferDTO> = [
  {
    title: "Direction",
    key: "direction",
    width: 100,
    render: (row) => h(NTag, { size: "small" }, { default: () => row.direction }),
  },
  {
    title: "Object",
    key: "key",
    ellipsis: { tooltip: true },
    render: (row) => `${row.bucket}/${row.key}`,
  },
  {
    title: "Transferred",
    key: "bytesTransferred",
    width: 120,
    render: (row) => formatBytes(row.bytesTransferred),
  },
  {
    title: "Status",
    key: "status",
    width: 110,
    render: (row) =>
      h(NTag, { size: "small", type: statusTagType(row.status) }, { default: () => row.status }),
  },
  {
    title: "Error",
    key: "error",
    ellipsis: { tooltip: true },
    render: (row) => row.error || "—",
  },
];

async function refresh() {
  if (!accountsStore.activeAccount) return;
  await transfersStore.loadHistory(accountsStore.activeAccount.id);
}

async function onCancel(id: string) {
  try {
    await transfersStore.cancelTransfer(id);
    message.info("Cancellation requested.");
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err));
  }
}

onMounted(() => {
  transfersStore.subscribe();
  refresh();
});
</script>
