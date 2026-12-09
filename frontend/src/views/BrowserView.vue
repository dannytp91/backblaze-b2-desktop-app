<template>
  <n-space vertical :size="14">
    <n-space align="center" justify="space-between">
      <n-space align="center">
        <n-button size="small" @click="router.push('/buckets')">← Buckets</n-button>
        <n-breadcrumb>
          <n-breadcrumb-item @click="navigatePrefix('')">
            <strong>{{ bucketName }}</strong>
          </n-breadcrumb-item>
          <n-breadcrumb-item
            v-for="crumb in breadcrumbs"
            :key="crumb.prefix"
            @click="navigatePrefix(crumb.prefix)"
          >
            {{ crumb.label }}
          </n-breadcrumb-item>
        </n-breadcrumb>
      </n-space>

      <n-space>
        <n-button size="small" type="primary" @click="onUpload">
          Upload File
        </n-button>
        <n-button size="small" :loading="browserStore.loading" @click="reload">
          Refresh
        </n-button>
      </n-space>
    </n-space>

    <n-space align="center" justify="space-between">
      <n-space>
        <n-button
          v-for="cat in FORMAT_CATEGORIES"
          :key="cat"
          size="small"
          :type="browserStore.formatFilter === cat ? 'primary' : 'default'"
          :secondary="browserStore.formatFilter !== cat"
          @click="browserStore.setFilter(cat)"
        >
          {{ cat }}
        </n-button>
      </n-space>

      <n-text depth="3" style="font-size: 13px">
        <template v-if="browserStore.formatFilter === 'All'">
          Showing {{ browserStore.totalFileCount }} files
        </template>
        <template v-else>
          {{ browserStore.matchingFileCount }} {{ browserStore.formatFilter }} in first
          {{ browserStore.totalFileCount }} items
          <template v-if="browserStore.hasMore">
            —
            <n-button text type="primary" size="small" @click="browserStore.loadMore()">
              Load more
            </n-button>
          </template>
        </template>
      </n-text>
    </n-space>

    <n-alert v-if="browserStore.error" type="error">{{ browserStore.error }}</n-alert>

    <n-data-table
      virtual-scroll
      :max-height="520"
      :columns="columns"
      :data="browserStore.filteredItems"
      :loading="browserStore.loading"
      :row-key="(row: ObjectItem) => row.fileId || row.name"
      :bordered="true"
    />

    <n-space v-if="browserStore.hasMore" justify="center">
      <n-button :loading="browserStore.loading" @click="browserStore.loadMore()">
        Load More
      </n-button>
    </n-space>
  </n-space>
</template>

<script setup lang="ts">
import { computed, h, onMounted, watch } from "vue";
import { useRoute, useRouter } from "vue-router";
import { NButton, NSpace, useDialog, useMessage, type DataTableColumns } from "naive-ui";
import * as FileService from "../../bindings/b2desktop/internal/b2svc/fileservice";
import * as TransferService from "../../bindings/b2desktop/internal/b2svc/transferservice";
import type { ObjectItem } from "../../bindings/b2desktop/internal/b2client/models";
import { useBrowserStore } from "../stores/browser";
import { useTransfersStore } from "../stores/transfers";
import { useEditsStore } from "../stores/edits";
import { FORMAT_CATEGORIES } from "../utils/formatFilter";

const route = useRoute();
const router = useRouter();
const message = useMessage();
const dialog = useDialog();
const browserStore = useBrowserStore();
const transfersStore = useTransfersStore();
const editsStore = useEditsStore();

const bucketName = computed(() => decodeURIComponent(String(route.params.bucket || "")));

const breadcrumbs = computed(() => {
  const parts = browserStore.prefix.split("/").filter(Boolean);
  let acc = "";
  return parts.map((label) => {
    acc += `${label}/`;
    return { label, prefix: acc };
  });
});

function displayName(item: ObjectItem): string {
  const rel = item.name.startsWith(browserStore.prefix)
    ? item.name.slice(browserStore.prefix.length)
    : item.name;
  return item.isFolder ? `📁 ${rel}` : rel;
}

function formatBytes(bytes: number): string {
  if (!bytes) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const idx = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1);
  return `${(bytes / Math.pow(1024, idx)).toFixed(idx === 0 ? 0 : 1)} ${units[idx]}`;
}

const columns: DataTableColumns<ObjectItem> = [
  {
    title: "Name",
    key: "name",
    ellipsis: { tooltip: true },
    render(row) {
      if (row.isFolder) {
        return h(
          NButton,
          { text: true, type: "primary", onClick: () => navigatePrefix(row.name) },
          { default: () => displayName(row) },
        );
      }
      return displayName(row);
    },
  },
  {
    title: "Size",
    key: "size",
    width: 110,
    render: (row) => (row.isFolder ? "—" : formatBytes(row.size)),
  },
  {
    title: "Content Type",
    key: "contentType",
    width: 200,
    ellipsis: { tooltip: true },
    render: (row) => (row.isFolder ? "Folder" : row.contentType || "—"),
  },
  {
    title: "Uploaded",
    key: "uploadTimestamp",
    width: 180,
    render: (row) =>
      row.isFolder || !row.uploadTimestamp
        ? "—"
        : new Date(row.uploadTimestamp).toLocaleString(),
  },
  {
    title: "Actions",
    key: "actions",
    width: 240,
    render(row) {
      if (row.isFolder) return "—";
      return h(NSpace, { size: "small" }, {
        default: () => [
          h(
            NButton,
            { size: "small", secondary: true, onClick: () => onEdit(row) },
            { default: () => "Edit" },
          ),
          h(
            NButton,
            { size: "small", secondary: true, onClick: () => onDownload(row) },
            { default: () => "Download" },
          ),
          h(
            NButton,
            { size: "small", type: "error", quaternary: true, onClick: () => confirmDelete(row) },
            { default: () => "Delete" },
          ),
        ],
      });
    },
  },
];

function baseName(path: string): string {
  const normalized = path.replace(/\\/g, "/");
  const idx = normalized.lastIndexOf("/");
  return idx >= 0 ? normalized.slice(idx + 1) : normalized;
}

async function onUpload() {
  try {
    const localPath = await TransferService.PickUploadFile();
    if (!localPath) return;
    const key = `${browserStore.prefix}${baseName(localPath)}`;
    await transfersStore.enqueueUpload(bucketName.value, key, localPath);
    message.success(`Queued upload for ${key}`);
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err));
  }
}

async function onEdit(row: ObjectItem) {
  try {
    await editsStore.openForEdit(bucketName.value, row.name, row.fileId);
    message.info(`Opened ${baseName(row.name)} in external editor. Save to trigger re-upload prompt.`);
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err));
  }
}

async function onDownload(row: ObjectItem) {
  try {
    const destPath = await TransferService.PickDownloadPath(baseName(row.name));
    if (!destPath) return;
    await transfersStore.enqueueDownload(bucketName.value, row.name, destPath);
    message.success(`Queued download for ${baseName(row.name)}`);
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err));
  }
}

function confirmDelete(row: ObjectItem) {
  dialog.warning({
    title: "Delete Object",
    content: `Delete "${row.name}" (version ${row.fileId})? Older versions in B2 remain untouched.`,
    positiveText: "Delete",
    negativeText: "Cancel",
    onPositiveClick: async () => {
      try {
        await FileService.DeleteObject(bucketName.value, row.name, row.fileId);
        message.success(`Deleted ${row.name}`);
        await reload();
      } catch (err) {
        message.error(err instanceof Error ? err.message : String(err));
      }
    },
  });
}

function navigatePrefix(nextPrefix: string) {
  browserStore.loadPrefix(bucketName.value, nextPrefix);
}

function reload() {
  browserStore.loadPrefix(bucketName.value, browserStore.prefix);
}

onMounted(() => {
  browserStore.loadPrefix(bucketName.value, "");
});

watch(bucketName, (next) => {
  if (next) {
    browserStore.loadPrefix(next, "");
  }
});
</script>
