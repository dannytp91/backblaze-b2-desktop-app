<template>
  <n-space vertical :size="16">
    <n-space align="center" justify="space-between">
      <n-h2 style="margin: 0">Search &amp; Tags</n-h2>
      <n-button size="small" :loading="loading" @click="runSearch">Refresh</n-button>
    </n-space>

    <n-alert v-if="!accountsStore.activeAccount" type="warning">
      Select an account in
      <n-button text type="primary" @click="router.push('/accounts')">Accounts</n-button>
      first.
    </n-alert>

    <n-card>
      <n-space vertical :size="12">
        <n-space>
          <n-input
            v-model:value="query"
            placeholder="Full-text search (filename, content type, or indexed text)..."
            clearable
            style="width: 380px"
            @keyup.enter="runSearch"
          />
          <n-input
            v-model:value="bucketFilter"
            placeholder="Optional bucket filter"
            clearable
            style="width: 200px"
            @keyup.enter="runSearch"
          />
          <n-button type="primary" :loading="loading" @click="runSearch">Search</n-button>
        </n-space>

        <div v-if="availableTags.length > 0">
          <n-text depth="3" style="font-size: 12px; margin-right: 8px">Filter by tag:</n-text>
          <n-space :size="6" style="display: inline-flex; flex-wrap: wrap">
            <n-tag
              v-for="t in availableTags"
              :key="t.tag"
              size="small"
              checkable
              :checked="selectedTags.includes(t.tag)"
              @update:checked="(checked: boolean) => toggleTag(t.tag, checked)"
            >
              {{ t.tag }} ({{ t.count }})
            </n-tag>
          </n-space>
        </div>
      </n-space>
    </n-card>

    <n-alert v-if="error" type="error">{{ error }}</n-alert>

    <n-data-table
      :columns="columns"
      :data="results"
      :loading="loading"
      :row-key="(row: IndexedFileDTO) => row.id"
      :bordered="true"
    />

    <n-modal v-model:show="tagModal.open" preset="card" title="Add Manual Tag" style="width: 400px">
      <n-space vertical :size="12">
        <n-text depth="3">{{ tagModal.objectKey }}</n-text>
        <n-input
          v-model:value="tagModal.tag"
          placeholder="e.g. finance, tax-2026"
          @keyup.enter="onSaveTag"
        />
        <n-space justify="end">
          <n-button @click="tagModal.open = false">Cancel</n-button>
          <n-button type="primary" :loading="tagModal.saving" @click="onSaveTag">Add Tag</n-button>
        </n-space>
      </n-space>
    </n-modal>
  </n-space>
</template>

<script setup lang="ts">
import { h, onMounted, reactive, ref } from "vue";
import { useRouter } from "vue-router";
import { NButton, NSpace, NTag, useMessage, type DataTableColumns } from "naive-ui";
import * as SearchService from "../../bindings/b2desktop/internal/b2svc/searchservice";
import * as TransferService from "../../bindings/b2desktop/internal/b2svc/transferservice";
import type { IndexedFileDTO, TagCountDTO } from "../../bindings/b2desktop/internal/b2svc/models";
import { useAccountsStore } from "../stores/accounts";
import { useTransfersStore } from "../stores/transfers";

const router = useRouter();
const message = useMessage();
const accountsStore = useAccountsStore();
const transfersStore = useTransfersStore();

const query = ref("");
const bucketFilter = ref("");
const selectedTags = ref<string[]>([]);
const availableTags = ref<TagCountDTO[]>([]);
const results = ref<IndexedFileDTO[]>([]);
const loading = ref(false);
const error = ref("");

const tagModal = reactive({
  open: false,
  fileId: "",
  objectKey: "",
  tag: "",
  saving: false,
});

function formatBytes(bytes: number): string {
  if (!bytes) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const idx = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1);
  return `${(bytes / Math.pow(1024, idx)).toFixed(idx === 0 ? 0 : 1)} ${units[idx]}`;
}

function baseName(key: string): string {
  const idx = key.lastIndexOf("/");
  return idx >= 0 ? key.slice(idx + 1) : key;
}

const columns: DataTableColumns<IndexedFileDTO> = [
  {
    title: "Object",
    key: "objectKey",
    ellipsis: { tooltip: true },
    render: (row) => `${row.bucketName}/${row.objectKey}`,
  },
  {
    title: "Size",
    key: "sizeBytes",
    width: 100,
    render: (row) => formatBytes(row.sizeBytes),
  },
  {
    title: "Tags",
    key: "tags",
    render(row) {
      return h(
        NSpace,
        { size: "small" },
        {
          default: () => [
            ...(row.tags ?? []).map((tag) =>
              h(
                NTag,
                {
                  size: "small",
                  closable: true,
                  onClose: () => onRemoveTag(row.id, tag),
                },
                { default: () => tag },
              ),
            ),
            h(
              NButton,
              {
                size: "tiny",
                dashed: true,
                onClick: () => openAddTag(row),
              },
              { default: () => "+ Tag" },
            ),
          ],
        },
      );
    },
  },
  {
    title: "Actions",
    key: "actions",
    width: 170,
    render(row) {
      return h(
        NSpace,
        { size: "small" },
        {
          default: () => [
            h(
              NButton,
              {
                size: "small",
                onClick: () => router.push(`/browser/${encodeURIComponent(row.bucketName)}`),
              },
              { default: () => "Bucket" },
            ),
            h(
              NButton,
              {
                size: "small",
                secondary: true,
                onClick: () => onDownload(row),
              },
              { default: () => "Download" },
            ),
          ],
        },
      );
    },
  },
];

async function loadTags() {
  if (!accountsStore.activeAccount) return;
  try {
    availableTags.value = (await SearchService.ListTags()) ?? [];
  } catch {
    // Non-blocking
  }
}

async function runSearch() {
  if (!accountsStore.activeAccount) {
    results.value = [];
    return;
  }
  loading.value = true;
  error.value = "";
  try {
    results.value =
      (await SearchService.Search(query.value, bucketFilter.value, selectedTags.value, 100)) ?? [];
    await loadTags();
  } catch (err) {
    error.value = err instanceof Error ? err.message : String(err);
  } finally {
    loading.value = false;
  }
}

function toggleTag(tag: string, checked: boolean) {
  if (checked && !selectedTags.value.includes(tag)) {
    selectedTags.value = [...selectedTags.value, tag];
  } else if (!checked) {
    selectedTags.value = selectedTags.value.filter((t) => t !== tag);
  }
  runSearch();
}

function openAddTag(row: IndexedFileDTO) {
  tagModal.fileId = row.id;
  tagModal.objectKey = `${row.bucketName}/${row.objectKey}`;
  tagModal.tag = "";
  tagModal.open = true;
}

async function onSaveTag() {
  if (!tagModal.tag.trim()) return;
  tagModal.saving = true;
  try {
    await SearchService.AddTag(tagModal.fileId, tagModal.tag);
    tagModal.open = false;
    message.success("Tag added.");
    await runSearch();
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err));
  } finally {
    tagModal.saving = false;
  }
}

async function onRemoveTag(fileIndexId: string, tag: string) {
  try {
    await SearchService.RemoveTag(fileIndexId, tag);
    await runSearch();
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err));
  }
}

async function onDownload(row: IndexedFileDTO) {
  try {
    const destPath = await TransferService.PickDownloadPath(baseName(row.objectKey));
    if (!destPath) return;
    await transfersStore.enqueueDownload(row.bucketName, row.objectKey, destPath);
    message.success(`Queued download for ${baseName(row.objectKey)}`);
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err));
  }
}

onMounted(runSearch);
</script>
