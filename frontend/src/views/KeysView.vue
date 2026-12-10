<template>
  <n-space vertical :size="16">
    <n-space align="center" justify="space-between">
      <n-h2 style="margin: 0">Application Keys</n-h2>
      <n-space>
        <n-button :loading="loading" @click="loadKeys()">Refresh</n-button>
        <n-button type="primary" :disabled="!accountsStore.activeAccount" @click="openCreateModal">
          Create Key
        </n-button>
      </n-space>
    </n-space>

    <n-alert v-if="!accountsStore.activeAccount" type="warning">
      Select or add an account in
      <n-button text type="primary" @click="router.push('/accounts')">Accounts</n-button>
      first.
    </n-alert>

    <n-alert v-if="error" type="error">{{ error }}</n-alert>

    <n-data-table
      :columns="columns"
      :data="keys"
      :loading="loading"
      :row-key="(row: AppKeyInfo) => row.id"
      :bordered="true"
    />

    <n-space v-if="nextCursor" justify="center">
      <n-button :loading="loading" @click="loadMore">Load More</n-button>
    </n-space>

    <!-- Create Key Modal -->
    <n-modal v-model:show="createModal.open" preset="card" title="Create Application Key" style="width: 520px">
      <n-form label-placement="top">
        <n-form-item label="Key Name" required>
          <n-input v-model:value="createModal.name" placeholder="e.g. backup-worker" />
        </n-form-item>

        <n-form-item label="Capabilities" required>
          <n-select
            v-model:value="createModal.capabilities"
            multiple
            filterable
            :options="CAPABILITY_OPTIONS"
            placeholder="Select B2 capabilities"
          />
        </n-form-item>

        <n-form-item label="Scope to Buckets (optional — leave empty for all buckets)">
          <n-select
            v-model:value="createModal.bucketIds"
            multiple
            clearable
            :options="bucketOptions"
            placeholder="All buckets"
          />
        </n-form-item>

        <n-form-item label="File Name Prefix (optional — requires bucket scope)">
          <n-input
            v-model:value="createModal.prefix"
            :disabled="createModal.bucketIds.length === 0"
            placeholder="e.g. backups/"
          />
        </n-form-item>

        <n-form-item label="Expires In (days, 0 = never)">
          <n-input-number v-model:value="createModal.validDays" :min="0" :max="3650" style="width: 100%" />
        </n-form-item>

        <n-alert v-if="createModal.error" type="error" style="margin-bottom: 12px">
          {{ createModal.error }}
        </n-alert>

        <n-space justify="end">
          <n-button :disabled="createModal.saving" @click="createModal.open = false">Cancel</n-button>
          <n-button type="primary" :loading="createModal.saving" @click="onCreateKey">Create</n-button>
        </n-space>
      </n-form>
    </n-modal>

    <!-- One-Time Secret Modal -->
    <n-modal v-model:show="secretModal.open" preset="card" title="Application Key Created" style="width: 480px">
      <n-space vertical :size="12">
        <n-alert type="warning">
          Backblaze B2 only shows the application key secret once. Copy and store it securely now.
        </n-alert>
        <div>
          <n-text depth="3" style="font-size: 12px">Key ID</n-text>
          <n-input :value="secretModal.id" readonly />
        </div>
        <div>
          <n-text depth="3" style="font-size: 12px">Application Key (Secret)</n-text>
          <n-input :value="secretModal.secret" readonly />
        </div>
        <n-space justify="end">
          <n-button @click="copySecret">Copy Secret</n-button>
          <n-button type="primary" @click="secretModal.open = false">Done</n-button>
        </n-space>
      </n-space>
    </n-modal>
  </n-space>
</template>

<script setup lang="ts">
import { computed, h, onMounted, reactive, ref } from "vue";
import { useRouter } from "vue-router";
import { NButton, NSpace, NTag, useDialog, useMessage, type DataTableColumns } from "naive-ui";
import * as KeyService from "../../bindings/b2desktop/internal/b2svc/keyservice";
import * as BucketService from "../../bindings/b2desktop/internal/b2svc/bucketservice";
import type { AppKeyInfo, BucketInfo } from "../../bindings/b2desktop/internal/b2client/models";
import { useAccountsStore } from "../stores/accounts";

const router = useRouter();
const message = useMessage();
const dialog = useDialog();
const accountsStore = useAccountsStore();

const CAPABILITY_OPTIONS = [
  "listBuckets",
  "readBuckets",
  "writeBuckets",
  "deleteBuckets",
  "listFiles",
  "readFiles",
  "writeFiles",
  "deleteFiles",
  "shareFiles",
  "listKeys",
  "writeKeys",
  "deleteKeys",
].map((c) => ({ label: c, value: c }));

const keys = ref<AppKeyInfo[]>([]);
const buckets = ref<BucketInfo[]>([]);
const nextCursor = ref("");
const loading = ref(false);
const error = ref("");

const bucketOptions = computed(() =>
  buckets.value.map((b) => ({ label: b.name, value: b.id })),
);

const bucketNameByID = computed(() => {
  const m = new Map<string, string>();
  for (const b of buckets.value) {
    m.set(b.id, b.name);
  }
  return m;
});

const createModal = reactive({
  open: false,
  name: "",
  capabilities: ["listBuckets", "listFiles", "readFiles"] as string[],
  bucketIds: [] as string[],
  prefix: "",
  validDays: 0,
  saving: false,
  error: "",
});

const secretModal = reactive({
  open: false,
  id: "",
  secret: "",
});

const columns: DataTableColumns<AppKeyInfo> = [
  { title: "Name", key: "name", width: 170, ellipsis: { tooltip: true } },
  { title: "Key ID", key: "id", width: 220, ellipsis: { tooltip: true } },
  {
    title: "Scope",
    key: "bucketIds",
    width: 170,
    render(row) {
      const ids = row.bucketIds ?? [];
      if (ids.length === 0) return "All Buckets";
      const names = ids.map((id) => bucketNameByID.value.get(id) ?? id);
      const label = names.join(", ");
      return row.prefix ? `${label} (${row.prefix})` : label;
    },
  },
  {
    title: "Capabilities",
    key: "capabilities",
    render(row) {
      const caps = row.capabilities ?? [];
      return h(
        NSpace,
        { size: 4, wrap: true },
        {
          default: () =>
            caps.map((cap) => h(NTag, { size: "tiny", bordered: false }, { default: () => cap })),
        },
      );
    },
  },
  {
    title: "Expires",
    key: "expires",
    width: 150,
    render: (row) => (row.expires ? new Date(row.expires).toLocaleDateString() : "Never"),
  },
  {
    title: "Actions",
    key: "actions",
    width: 90,
    render(row) {
      return h(
        NButton,
        { size: "small", type: "error", quaternary: true, onClick: () => confirmDelete(row) },
        { default: () => "Delete" },
      );
    },
  },
];

async function loadKeys() {
  if (!accountsStore.activeAccount) {
    keys.value = [];
    nextCursor.value = "";
    return;
  }
  loading.value = true;
  error.value = "";
  try {
    const [res, bkts] = await Promise.all([
      KeyService.ListKeys("", 100),
      BucketService.ListBuckets().catch(() => [] as BucketInfo[]),
    ]);
    keys.value = res.keys ?? [];
    nextCursor.value = res.nextCursor ?? "";
    buckets.value = bkts ?? [];
  } catch (err) {
    error.value = err instanceof Error ? err.message : String(err);
  } finally {
    loading.value = false;
  }
}

async function loadMore() {
  if (!nextCursor.value || loading.value) return;
  loading.value = true;
  error.value = "";
  try {
    const res = await KeyService.ListKeys(nextCursor.value, 100);
    keys.value = [...keys.value, ...(res.keys ?? [])];
    nextCursor.value = res.nextCursor ?? "";
  } catch (err) {
    error.value = err instanceof Error ? err.message : String(err);
  } finally {
    loading.value = false;
  }
}

function openCreateModal() {
  createModal.name = "";
  createModal.capabilities = ["listBuckets", "listFiles", "readFiles"];
  createModal.bucketIds = [];
  createModal.prefix = "";
  createModal.validDays = 0;
  createModal.error = "";
  createModal.open = true;
}

async function onCreateKey() {
  createModal.saving = true;
  createModal.error = "";
  try {
    const created = await KeyService.CreateKey({
      name: createModal.name,
      capabilities: createModal.capabilities,
      bucketIds: createModal.bucketIds,
      prefix: createModal.bucketIds.length > 0 ? createModal.prefix : "",
      validSeconds: (createModal.validDays || 0) * 86400,
    });
    createModal.open = false;
    secretModal.id = created.id;
    secretModal.secret = created.secret ?? "";
    secretModal.open = true;
    await loadKeys();
  } catch (err) {
    createModal.error = err instanceof Error ? err.message : String(err);
  } finally {
    createModal.saving = false;
  }
}

async function copySecret() {
  try {
    await navigator.clipboard.writeText(secretModal.secret);
    message.success("Application key secret copied.");
  } catch {
    message.warning("Clipboard write failed; copy the secret manually from the input field.");
  }
}

function confirmDelete(row: AppKeyInfo) {
  dialog.warning({
    title: "Delete Application Key",
    content: `Permanently delete key "${row.name}" (${row.id})? Any clients using this key will immediately lose access.`,
    positiveText: "Delete",
    negativeText: "Cancel",
    onPositiveClick: async () => {
      try {
        await KeyService.DeleteKey(row.id);
        message.success(`Deleted key ${row.name}.`);
        await loadKeys();
      } catch (err) {
        message.error(err instanceof Error ? err.message : String(err));
      }
    },
  });
}

onMounted(loadKeys);
</script>
