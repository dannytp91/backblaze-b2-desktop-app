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
        <n-button size="small" secondary @click="openUnfinished">
          Unfinished Uploads
        </n-button>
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

    <!-- File Versions Drawer -->
    <n-drawer v-model:show="versionsOpen" :width="680" placement="right">
      <n-drawer-content :title="versionsTarget ? `Versions — ${baseName(versionsTarget.name)}` : 'File Versions'" closable>
        <n-space vertical :size="12">
          <n-space align="center" justify="space-between">
            <n-text depth="3" style="font-size: 12px; word-break: break-all">
              {{ versionsTarget?.name }}
            </n-text>
            <n-button size="small" :loading="versionsLoading" @click="loadVersions">
              Refresh
            </n-button>
          </n-space>

          <n-alert v-if="versionsError" type="error">{{ versionsError }}</n-alert>

          <n-data-table
            :columns="versionColumns"
            :data="versionsList"
            :loading="versionsLoading"
            :row-key="(row: ObjectVersion) => row.fileId"
            :bordered="true"
            size="small"
          />
        </n-space>
      </n-drawer-content>
    </n-drawer>

    <!-- Rename Object Modal -->
    <n-modal v-model:show="renameOpen" preset="dialog" title="Rename Object">
      <n-space vertical :size="12" style="margin-top: 8px">
        <n-text depth="3" style="font-size: 13px">
          Server-side copy + delete (files ≥ 5 GB use B2 Compose automatically). By default, only the current version is moved.
        </n-text>
        <n-input
          v-model:value="renameNewKey"
          placeholder="New object key (e.g. folder/file.pdf)"
          :disabled="renameSubmitting"
          @keyup.enter="submitRename"
        />
        <n-checkbox v-model:checked="renameDeleteOldVersions" :disabled="renameSubmitting">
          Also delete older versions of the original key
        </n-checkbox>
        <n-alert v-if="renameError" type="error">{{ renameError }}</n-alert>
      </n-space>
      <template #action>
        <n-space>
          <n-button :disabled="renameSubmitting" @click="renameOpen = false">Cancel</n-button>
          <n-button
            type="primary"
            :loading="renameSubmitting"
            :disabled="!renameNewKey.trim() || renameNewKey.trim() === renameTarget?.name"
            @click="submitRename"
          >
            Rename
          </n-button>
        </n-space>
      </template>
    </n-modal>

    <!-- Download / Share URL Modal -->
    <n-modal v-model:show="urlOpen" preset="dialog" title="Download / Share URL" style="width: 560px">
      <n-space vertical :size="12" style="margin-top: 8px">
        <n-text depth="3" style="font-size: 12px; word-break: break-all">
          {{ urlTarget?.name }}
        </n-text>
        <n-space align="center">
          <n-select
            v-model:value="urlValidSeconds"
            :options="urlExpiryOptions"
            style="width: 240px"
            :disabled="urlLoading"
          />
          <n-checkbox
            v-model:checked="urlAsAttachment"
            :disabled="urlLoading || urlValidSeconds === 0"
          >
            Force download (attachment)
          </n-checkbox>
        </n-space>
        <n-space>
          <n-button type="primary" size="small" :loading="urlLoading" @click="generateUrl">
            Generate URL
          </n-button>
          <n-button v-if="urlResult" size="small" secondary @click="copyGeneratedUrl">
            Copy URL
          </n-button>
        </n-space>
        <n-alert v-if="urlError" type="error">{{ urlError }}</n-alert>
        <template v-if="urlResult">
          <n-input
            :value="urlResult.url"
            type="textarea"
            :autosize="{ minRows: 2, maxRows: 4 }"
            readonly
          />
          <n-text depth="3" style="font-size: 12px">
            <template v-if="urlResult.isSigned">
              Signed URL — expires {{ new Date(urlResult.expiresAt).toLocaleString() }}
            </template>
            <template v-else>
              Public bucket URL (no expiration)
            </template>
          </n-text>
        </template>
      </n-space>
      <template #action>
        <n-button @click="urlOpen = false">Close</n-button>
      </template>
    </n-modal>

    <!-- Unfinished Large-File Uploads Drawer -->
    <n-drawer v-model:show="unfinishedOpen" :width="680" placement="right">
      <n-drawer-content :title="`Unfinished Uploads — ${bucketName}`" closable>
        <n-space vertical :size="12">
          <n-space align="center" justify="space-between">
            <n-text depth="3" style="font-size: 12px">
              Incomplete large-file uploads incur B2 storage charges until completed or canceled.
            </n-text>
            <n-button size="small" :loading="unfinishedLoading" @click="loadUnfinished">
              Refresh
            </n-button>
          </n-space>

          <n-alert v-if="unfinishedError" type="error">{{ unfinishedError }}</n-alert>

          <n-data-table
            :columns="unfinishedColumns"
            :data="unfinishedList"
            :loading="unfinishedLoading"
            :row-key="(row: UnfinishedUpload) => row.fileId"
            :bordered="true"
            size="small"
          />
        </n-space>
      </n-drawer-content>
    </n-drawer>

    <!-- In-App Media / File Preview Modal -->
    <n-modal
      v-model:show="previewOpen"
      preset="card"
      :title="previewTarget ? baseName(previewTarget.name) : 'Preview'"
      style="width: min(900px, 92vw)"
      @after-leave="resetPreview"
    >
      <n-space vertical :size="10">
        <n-text depth="3" style="font-size: 12px; word-break: break-all">
          {{ previewTarget?.name }}
          <template v-if="previewTarget"> · {{ formatBytes(previewTarget.size) }}</template>
        </n-text>

        <n-alert v-if="previewError" type="error">{{ previewError }}</n-alert>

        <div v-if="previewMediaKind === 'image'" style="text-align: center">
          <img
            :src="previewSrc"
            :alt="previewTarget?.name"
            style="max-width: 100%; max-height: 68vh; object-fit: contain; border-radius: 4px"
            @error="previewError = 'Failed to load image preview'"
          />
        </div>

        <iframe
          v-else-if="previewMediaKind === 'pdf'"
          :src="previewSrc"
          style="width: 100%; height: 68vh; border: 1px solid var(--n-border-color); border-radius: 4px"
        />

        <video
          v-else-if="previewMediaKind === 'video'"
          :src="previewSrc"
          controls
          style="width: 100%; max-height: 68vh; border-radius: 4px"
          @error="previewError = 'Failed to load video preview'"
        />

        <audio
          v-else-if="previewMediaKind === 'audio'"
          :src="previewSrc"
          controls
          style="width: 100%"
          @error="previewError = 'Failed to load audio preview'"
        />

        <template v-else-if="previewMediaKind === 'text'">
          <n-spin :show="previewTextLoading">
            <pre
              style="max-height: 62vh; overflow: auto; margin: 0; padding: 12px; font-size: 12px; line-height: 1.5; background: rgba(128, 128, 128, 0.08); border-radius: 4px; white-space: pre-wrap; word-break: break-word"
            >{{ previewTextContent }}</pre>
          </n-spin>
          <n-text v-if="previewTextTruncated" depth="3" style="font-size: 12px">
            Showing first 512 KB. Download file to view full contents.
          </n-text>
        </template>
      </n-space>

      <template #footer>
        <n-space justify="end">
          <n-button v-if="previewTarget" size="small" secondary @click="onEdit(previewTarget)">
            Edit
          </n-button>
          <n-button v-if="previewTarget" size="small" secondary @click="onDownload(previewTarget)">
            Download
          </n-button>
          <n-button size="small" type="primary" @click="previewOpen = false">Close</n-button>
        </n-space>
      </template>
    </n-modal>
  </n-space>
</template>

<script setup lang="ts">
import { computed, h, onMounted, ref, watch, type VNodeChild } from "vue";
import { useRoute, useRouter } from "vue-router";
import {
  NButton,
  NDropdown,
  NSpace,
  NTag,
  useDialog,
  useMessage,
  type DataTableColumns,
  type DropdownOption,
} from "naive-ui";
import * as FileService from "../../bindings/b2desktop/internal/b2svc/fileservice";
import * as TransferService from "../../bindings/b2desktop/internal/b2svc/transferservice";
import type {
  DownloadURLResult,
  ObjectItem,
  ObjectVersion,
  UnfinishedUpload,
} from "../../bindings/b2desktop/internal/b2client/models";
import { useBrowserStore } from "../stores/browser";
import { useTransfersStore } from "../stores/transfers";
import { useEditsStore } from "../stores/edits";
import { FORMAT_CATEGORIES } from "../utils/formatFilter";
import { previewKind, previewUrl, type PreviewKind } from "../utils/preview";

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
      if (previewKind(row.name, row.contentType) !== null) {
        return h(
          NButton,
          { text: true, onClick: () => openPreview(row) },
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
      const menuOptions: DropdownOption[] = [
        ...(previewKind(row.name, row.contentType) !== null
          ? [{ label: "Preview", key: "preview" }]
          : []),
        { label: "Copy / Share URL", key: "share-url" },
        { label: "File Versions", key: "versions" },
        { label: "Rename", key: "rename" },
        { type: "divider", key: "d1" },
        { label: "Delete", key: "delete" },
      ];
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
            NDropdown,
            {
              trigger: "click",
              options: menuOptions,
              onSelect: (key: string) => onRowAction(key, row),
            },
            {
              default: () =>
                h(
                  NButton,
                  { size: "small", quaternary: true },
                  { default: () => "More ▾" },
                ),
            },
          ),
        ],
      });
    },
  },
];

// --- File Versions drawer state & actions ---
const versionsOpen = ref(false);
const versionsTarget = ref<ObjectItem | null>(null);
const versionsList = ref<ObjectVersion[]>([]);
const versionsLoading = ref(false);
const versionsError = ref("");

function versionTag(v: ObjectVersion): { label: string; type: "success" | "default" | "warning" | "info" } {
  if (v.action === "hide") return { label: "Hide Marker", type: "warning" };
  if (v.action === "start") return { label: "Unfinished", type: "info" };
  return v.isLatest ? { label: "Latest", type: "success" } : { label: "Previous", type: "default" };
}

const versionColumns: DataTableColumns<ObjectVersion> = [
  {
    title: "State",
    key: "action",
    width: 110,
    render(v) {
      const tag = versionTag(v);
      return h(NTag, { size: "small", type: tag.type, bordered: false }, { default: () => tag.label });
    },
  },
  {
    title: "Size",
    key: "size",
    width: 90,
    render: (v) => (v.action === "hide" ? "—" : formatBytes(v.size)),
  },
  {
    title: "Uploaded",
    key: "uploadTimestamp",
    width: 170,
    render: (v) => (v.uploadTimestamp ? new Date(v.uploadTimestamp).toLocaleString() : "—"),
  },
  {
    title: "Actions",
    key: "actions",
    width: 220,
    render(v) {
      const buttons: VNodeChild[] = [];
      if (v.action === "upload") {
        buttons.push(
          h(
            NButton,
            { size: "tiny", secondary: true, onClick: () => onDownloadVersion(v) },
            { default: () => "Download" },
          ),
        );
        if (!v.isLatest) {
          buttons.push(
            h(
              NButton,
              { size: "tiny", type: "primary", secondary: true, onClick: () => confirmRestoreVersion(v) },
              { default: () => "Restore" },
            ),
          );
        }
      }
      buttons.push(
        h(
          NButton,
          { size: "tiny", type: "error", quaternary: true, onClick: () => confirmDeleteVersion(v) },
          { default: () => "Delete" },
        ),
      );
      return h(NSpace, { size: "small" }, { default: () => buttons });
    },
  },
];

async function openVersions(row: ObjectItem) {
  versionsTarget.value = row;
  versionsOpen.value = true;
  await loadVersions();
}

async function loadVersions() {
  if (!versionsTarget.value) return;
  versionsLoading.value = true;
  versionsError.value = "";
  try {
    const list = await FileService.ListVersions(bucketName.value, versionsTarget.value.name);
    versionsList.value = list ?? [];
  } catch (err) {
    versionsError.value = err instanceof Error ? err.message : String(err);
  } finally {
    versionsLoading.value = false;
  }
}

async function onDownloadVersion(v: ObjectVersion) {
  try {
    const destPath = await TransferService.PickDownloadPath(baseName(v.name));
    if (!destPath) return;
    await FileService.DownloadVersion(bucketName.value, v.fileId, destPath);
    message.success(`Downloaded version ${v.fileId.slice(-8)} to ${destPath}`);
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err));
  }
}

function confirmRestoreVersion(v: ObjectVersion) {
  dialog.info({
    title: "Restore Version",
    content: `Restore version from ${new Date(v.uploadTimestamp).toLocaleString()} as the latest version of "${v.name}"? Uses server-side copy (or B2 Compose for files ≥ 5 GB) and keeps existing version history.`,
    positiveText: "Restore",
    negativeText: "Cancel",
    onPositiveClick: async () => {
      try {
        await FileService.RestoreVersion(bucketName.value, v.name, v.fileId);
        message.success(`Restored ${baseName(v.name)}`);
        await Promise.all([loadVersions(), reload()]);
      } catch (err) {
        message.error(err instanceof Error ? err.message : String(err));
      }
    },
  });
}

function confirmDeleteVersion(v: ObjectVersion) {
  dialog.warning({
    title: "Delete Version",
    content: `Permanently delete version ${v.fileId} of "${v.name}"?`,
    positiveText: "Delete",
    negativeText: "Cancel",
    onPositiveClick: async () => {
      try {
        await FileService.DeleteObject(bucketName.value, v.name, v.fileId);
        message.success("Version deleted");
        await Promise.all([loadVersions(), reload()]);
      } catch (err) {
        message.error(err instanceof Error ? err.message : String(err));
      }
    },
  });
}

// --- Rename Object modal state & actions ---
const renameOpen = ref(false);
const renameTarget = ref<ObjectItem | null>(null);
const renameNewKey = ref("");
const renameDeleteOldVersions = ref(false);
const renameSubmitting = ref(false);
const renameError = ref("");

function openRename(row: ObjectItem) {
  renameTarget.value = row;
  renameNewKey.value = row.name;
  renameDeleteOldVersions.value = false;
  renameError.value = "";
  renameOpen.value = true;
}

async function submitRename() {
  if (!renameTarget.value) return;
  const nextKey = renameNewKey.value.trim();
  if (!nextKey || nextKey === renameTarget.value.name) return;
  renameSubmitting.value = true;
  renameError.value = "";
  try {
    await FileService.RenameObject(
      bucketName.value,
      renameTarget.value.name,
      renameTarget.value.fileId,
      nextKey,
      renameDeleteOldVersions.value,
    );
    message.success(`Renamed to ${nextKey}`);
    renameOpen.value = false;
    await reload();
  } catch (err) {
    renameError.value = err instanceof Error ? err.message : String(err);
    // Refresh in case the copy succeeded before a partial delete failure.
    void reload();
  } finally {
    renameSubmitting.value = false;
  }
}

function onRowAction(action: string, row: ObjectItem) {
  if (action === "preview") {
    void openPreview(row);
  } else if (action === "share-url") {
    openShareUrl(row);
  } else if (action === "versions") {
    void openVersions(row);
  } else if (action === "rename") {
    openRename(row);
  } else if (action === "delete") {
    confirmDelete(row);
  }
}

// --- In-App Media / File Preview modal state & actions ---
const MAX_TEXT_PREVIEW_BYTES = 512 * 1024;
const previewOpen = ref(false);
const previewTarget = ref<ObjectItem | null>(null);
const previewMediaKind = ref<PreviewKind>(null);
const previewSrc = ref("");
const previewError = ref("");
const previewTextContent = ref("");
const previewTextLoading = ref(false);
const previewTextTruncated = ref(false);
let previewAbort: AbortController | null = null;

async function openPreview(row: ObjectItem) {
  const kind = previewKind(row.name, row.contentType);
  if (!kind) return;
  previewAbort?.abort();
  previewTarget.value = row;
  previewMediaKind.value = kind;
  previewSrc.value = previewUrl(bucketName.value, row.name, row.fileId, row.contentType);
  previewError.value = "";
  previewTextContent.value = "";
  previewTextTruncated.value = false;
  previewOpen.value = true;

  if (kind === "text") {
    previewTextLoading.value = true;
    previewAbort = new AbortController();
    try {
      const resp = await fetch(previewSrc.value, { signal: previewAbort.signal });
      if (!resp.ok) {
        throw new Error(`Preview failed (HTTP ${resp.status})`);
      }
      const reader = resp.body?.getReader();
      if (!reader) {
        previewTextContent.value = await resp.text();
        return;
      }
      const chunks: Uint8Array[] = [];
      let total = 0;
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        if (total + value.byteLength > MAX_TEXT_PREVIEW_BYTES) {
          chunks.push(value.subarray(0, MAX_TEXT_PREVIEW_BYTES - total));
          previewTextTruncated.value = true;
          await reader.cancel();
          break;
        }
        chunks.push(value);
        total += value.byteLength;
      }
      const combined = new Uint8Array(chunks.reduce((acc, c) => acc + c.byteLength, 0));
      let offset = 0;
      for (const c of chunks) {
        combined.set(c, offset);
        offset += c.byteLength;
      }
      previewTextContent.value = new TextDecoder("utf-8", { fatal: false }).decode(combined);
    } catch (err) {
      if ((err as { name?: string })?.name !== "AbortError") {
        previewError.value = err instanceof Error ? err.message : String(err);
      }
    } finally {
      previewTextLoading.value = false;
    }
  }
}

function resetPreview() {
  previewAbort?.abort();
  previewAbort = null;
  previewSrc.value = "";
  previewTarget.value = null;
  previewMediaKind.value = null;
  previewError.value = "";
  previewTextContent.value = "";
  previewTextTruncated.value = false;
}

// --- Download / Share URL modal state & actions ---
const urlOpen = ref(false);
const urlTarget = ref<ObjectItem | null>(null);
const urlValidSeconds = ref<number>(3600);
const urlAsAttachment = ref(false);
const urlLoading = ref(false);
const urlError = ref("");
const urlResult = ref<DownloadURLResult | null>(null);

const urlExpiryOptions = [
  { label: "15 minutes (signed)", value: 900 },
  { label: "1 hour (signed)", value: 3600 },
  { label: "24 hours (signed)", value: 86400 },
  { label: "7 days — B2 max (signed)", value: 604800 },
  { label: "Public URL (no expiry, allPublic)", value: 0 },
];

function openShareUrl(row: ObjectItem) {
  urlTarget.value = row;
  urlValidSeconds.value = 3600;
  urlAsAttachment.value = false;
  urlError.value = "";
  urlResult.value = null;
  urlOpen.value = true;
}

async function generateUrl() {
  if (!urlTarget.value) return;
  urlLoading.value = true;
  urlError.value = "";
  try {
    urlResult.value = await FileService.GetDownloadURL(
      bucketName.value,
      urlTarget.value.name,
      urlValidSeconds.value,
      urlValidSeconds.value > 0 && urlAsAttachment.value,
    );
  } catch (err) {
    urlResult.value = null;
    urlError.value = err instanceof Error ? err.message : String(err);
  } finally {
    urlLoading.value = false;
  }
}

async function copyGeneratedUrl() {
  if (!urlResult.value) return;
  try {
    await navigator.clipboard.writeText(urlResult.value.url);
    message.success("URL copied to clipboard");
  } catch {
    message.error("Clipboard copy failed; select and copy manually");
  }
}

// --- Unfinished Large-File Uploads drawer state & actions ---
const unfinishedOpen = ref(false);
const unfinishedList = ref<UnfinishedUpload[]>([]);
const unfinishedLoading = ref(false);
const unfinishedError = ref("");

const unfinishedColumns: DataTableColumns<UnfinishedUpload> = [
  {
    title: "Object Key",
    key: "name",
    ellipsis: { tooltip: true },
  },
  {
    title: "Started",
    key: "uploadTimestamp",
    width: 170,
    render: (u) => (u.uploadTimestamp ? new Date(u.uploadTimestamp).toLocaleString() : "—"),
  },
  {
    title: "Action",
    key: "action",
    width: 100,
    render(u) {
      return h(
        NButton,
        { size: "tiny", type: "error", secondary: true, onClick: () => confirmCancelUnfinished(u) },
        { default: () => "Cancel" },
      );
    },
  },
];

async function openUnfinished() {
  unfinishedOpen.value = true;
  await loadUnfinished();
}

async function loadUnfinished() {
  unfinishedLoading.value = true;
  unfinishedError.value = "";
  try {
    const list = await FileService.ListUnfinishedUploads(bucketName.value, "");
    unfinishedList.value = list ?? [];
  } catch (err) {
    unfinishedError.value = err instanceof Error ? err.message : String(err);
  } finally {
    unfinishedLoading.value = false;
  }
}

function confirmCancelUnfinished(u: UnfinishedUpload) {
  dialog.warning({
    title: "Cancel Unfinished Upload",
    content: `Cancel unfinished large-file upload "${u.name}" (${u.fileId}) and discard uploaded parts?`,
    positiveText: "Cancel Upload",
    negativeText: "Keep",
    onPositiveClick: async () => {
      try {
        await FileService.CancelUnfinishedUpload(bucketName.value, u.name, u.fileId);
        message.success(`Canceled unfinished upload ${baseName(u.name)}`);
        await loadUnfinished();
      } catch (err) {
        message.error(err instanceof Error ? err.message : String(err));
      }
    },
  });
}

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
