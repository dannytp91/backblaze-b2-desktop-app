<template>
  <n-space vertical :size="16">
    <n-space align="center" justify="space-between">
      <n-h2 style="margin: 0">Buckets</n-h2>
      <n-space>
        <n-button :loading="loading" @click="loadBuckets">Refresh</n-button>
        <n-button type="primary" :disabled="!accountsStore.activeAccount" @click="createModal.open = true">
          Create Bucket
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
      :data="buckets"
      :loading="loading"
      :bordered="true"
    />

    <n-alert type="info" title="Control Plane">
      Manage Lifecycle &amp; CORS rules via each bucket's <strong>Rules</strong> button, or manage B2 application keys in
      <n-button text type="primary" @click="router.push('/keys')">App Keys</n-button>.
    </n-alert>

    <!-- Bucket Rules Drawer (Lifecycle + CORS) -->
    <n-drawer v-model:show="rulesDrawer.open" :width="720" placement="right">
      <n-drawer-content :title="`Bucket Rules — ${rulesDrawer.bucket}`" closable>
        <n-spin :show="rulesDrawer.loading">
          <n-alert v-if="rulesDrawer.error" type="error" style="margin-bottom: 12px">
            {{ rulesDrawer.error }}
          </n-alert>

          <n-tabs type="line" animated>
            <n-tab-pane name="lifecycle" tab="Lifecycle Rules">
              <n-space vertical :size="12">
                <n-space justify="space-between" align="center">
                  <n-text depth="3" style="font-size: 12px">
                    Day count 0 disables a threshold. Non-zero hide/delete rules permanently remove old versions.
                  </n-text>
                  <n-space size="small">
                    <n-button size="small" secondary @click="addUnfinishedPreset">
                      + 7d Unfinished Cleanup
                    </n-button>
                    <n-button size="small" @click="addLifecycleRule">+ Add Rule</n-button>
                  </n-space>
                </n-space>

                <n-card
                  v-for="(rule, idx) in rulesDrawer.lifecycle"
                  :key="idx"
                  size="small"
                  :title="`Rule ${idx + 1}`"
                >
                  <template #header-extra>
                    <n-button size="tiny" type="error" quaternary @click="rulesDrawer.lifecycle.splice(idx, 1)">
                      Remove
                    </n-button>
                  </template>
                  <n-form label-placement="top" size="small">
                    <n-form-item label="Prefix (blank = entire bucket)">
                      <n-input v-model:value="rule.prefix" placeholder="e.g. logs/" />
                    </n-form-item>
                    <n-space>
                      <n-form-item label="Days new → hidden">
                        <n-input-number v-model:value="rule.daysNewUntilHidden" :min="0" style="width: 150px" />
                      </n-form-item>
                      <n-form-item label="Days hidden → deleted">
                        <n-input-number v-model:value="rule.daysHiddenUntilDeleted" :min="0" style="width: 150px" />
                      </n-form-item>
                      <n-form-item label="Days unfinished → canceled">
                        <n-input-number v-model:value="rule.daysUnfinishedUntilCanceled" :min="0" style="width: 170px" />
                      </n-form-item>
                    </n-space>
                  </n-form>
                </n-card>

                <n-empty v-if="rulesDrawer.lifecycle.length === 0" description="No lifecycle rules configured" />

                <n-space justify="end">
                  <n-button type="primary" :loading="rulesDrawer.savingLifecycle" @click="saveLifecycleRules">
                    Save Lifecycle Rules
                  </n-button>
                </n-space>
              </n-space>
            </n-tab-pane>

            <n-tab-pane name="cors" tab="CORS Rules">
              <n-space vertical :size="12">
                <n-space justify="space-between" align="center">
                  <n-text depth="3" style="font-size: 12px">
                    Enter comma-separated values for origins, operations, and headers.
                  </n-text>
                  <n-button size="small" @click="addCorsRule">+ Add CORS Rule</n-button>
                </n-space>

                <n-card
                  v-for="(rule, idx) in rulesDrawer.cors"
                  :key="idx"
                  size="small"
                  :title="rule.name || `CORS Rule ${idx + 1}`"
                >
                  <template #header-extra>
                    <n-button size="tiny" type="error" quaternary @click="rulesDrawer.cors.splice(idx, 1)">
                      Remove
                    </n-button>
                  </template>
                  <n-form label-placement="top" size="small">
                    <n-form-item label="Rule Name">
                      <n-input v-model:value="rule.name" placeholder="e.g. web-downloads" />
                    </n-form-item>
                    <n-form-item label="Allowed Origins (comma-separated)">
                      <n-input v-model:value="rule.allowedOriginsText" placeholder="https://example.com, *" />
                    </n-form-item>
                    <n-form-item label="Allowed Operations (comma-separated)">
                      <n-input
                        v-model:value="rule.allowedOperationsText"
                        placeholder="b2_download_file_by_name, b2_download_file_by_id"
                      />
                    </n-form-item>
                    <n-form-item label="Allowed Headers (comma-separated, optional)">
                      <n-input v-model:value="rule.allowedHeadersText" placeholder="*, authorization" />
                    </n-form-item>
                    <n-form-item label="Expose Headers (comma-separated, optional)">
                      <n-input v-model:value="rule.exposeHeadersText" placeholder="x-bz-content-sha1" />
                    </n-form-item>
                    <n-form-item label="Max Age (seconds)">
                      <n-input-number v-model:value="rule.maxAgeSeconds" :min="0" style="width: 180px" />
                    </n-form-item>
                  </n-form>
                </n-card>

                <n-empty v-if="rulesDrawer.cors.length === 0" description="No CORS rules configured" />

                <n-space justify="end">
                  <n-button type="primary" :loading="rulesDrawer.savingCors" @click="saveCorsRules">
                    Save CORS Rules
                  </n-button>
                </n-space>
              </n-space>
            </n-tab-pane>
          </n-tabs>
        </n-spin>
      </n-drawer-content>
    </n-drawer>

    <n-modal v-model:show="createModal.open" preset="card" title="Create Bucket" style="width: 440px">
      <n-form label-placement="top">
        <n-form-item label="Bucket Name">
          <n-input v-model:value="createModal.name" placeholder="globally-unique-bucket-name" />
        </n-form-item>
        <n-form-item label="Visibility">
          <n-select
            v-model:value="createModal.type"
            :options="[
              { label: 'Private (allPrivate)', value: 'allPrivate' },
              { label: 'Public (allPublic)', value: 'allPublic' },
            ]"
          />
        </n-form-item>
        <n-space justify="end">
          <n-button @click="createModal.open = false">Cancel</n-button>
          <n-button type="primary" :loading="createModal.saving" @click="onCreate">Create</n-button>
        </n-space>
      </n-form>
    </n-modal>
  </n-space>
</template>

<script setup lang="ts">
import { h, onMounted, reactive, ref } from "vue";
import { useRouter } from "vue-router";
import { NButton, NSpace, NTag, useDialog, useMessage, type DataTableColumns } from "naive-ui";
import * as BucketService from "../../bindings/b2desktop/internal/b2svc/bucketservice";
import type { BucketInfo, LifecycleRule } from "../../bindings/b2desktop/internal/b2client/models";
import { useAccountsStore } from "../stores/accounts";

const router = useRouter();
const message = useMessage();
const dialog = useDialog();
const accountsStore = useAccountsStore();

const buckets = ref<BucketInfo[]>([]);
const loading = ref(false);
const error = ref("");

const createModal = reactive({
  open: false,
  name: "",
  type: "allPrivate",
  saving: false,
});

const columns: DataTableColumns<BucketInfo> = [
  {
    title: "Bucket Name",
    key: "name",
    render(row) {
      return h(
        NButton,
        {
          text: true,
          type: "primary",
          onClick: () => router.push(`/browser/${encodeURIComponent(row.name)}`),
        },
        { default: () => row.name },
      );
    },
  },
  {
    title: "Visibility",
    key: "type",
    width: 140,
    render(row) {
      return h(
        NTag,
        { size: "small", type: row.type === "allPublic" ? "warning" : "default" },
        { default: () => row.type || "unknown" },
      );
    },
  },
  {
    title: "Actions",
    key: "actions",
    width: 340,
    render(row) {
      const nextType = row.type === "allPublic" ? "allPrivate" : "allPublic";
      return h(NSpace, { size: "small" }, {
        default: () => [
          h(
            NButton,
            {
              size: "small",
              onClick: () => router.push(`/browser/${encodeURIComponent(row.name)}`),
            },
            { default: () => "Browse" },
          ),
          h(
            NButton,
            {
              size: "small",
              secondary: true,
              onClick: () => openRules(row.name),
            },
            { default: () => "Rules" },
          ),
          h(
            NButton,
            {
              size: "small",
              secondary: true,
              onClick: () => onToggleType(row.name, nextType),
            },
            { default: () => (nextType === "allPublic" ? "Make Public" : "Make Private") },
          ),
          h(
            NButton,
            {
              size: "small",
              type: "error",
              quaternary: true,
              onClick: () => confirmDelete(row.name),
            },
            { default: () => "Delete" },
          ),
        ],
      });
    },
  },
];

async function loadBuckets() {
  if (!accountsStore.activeAccount) {
    buckets.value = [];
    return;
  }
  loading.value = true;
  error.value = "";
  try {
    buckets.value = (await BucketService.ListBuckets()) ?? [];
  } catch (err) {
    error.value = err instanceof Error ? err.message : String(err);
  } finally {
    loading.value = false;
  }
}

async function onCreate() {
  createModal.saving = true;
  try {
    await BucketService.CreateBucket(createModal.name, createModal.type);
    createModal.open = false;
    createModal.name = "";
    message.success("Bucket created.");
    await loadBuckets();
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err));
  } finally {
    createModal.saving = false;
  }
}

async function onToggleType(name: string, nextType: string) {
  try {
    await BucketService.UpdateBucketType(name, nextType);
    message.success(`Updated ${name} to ${nextType}.`);
    await loadBuckets();
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err));
  }
}

function confirmDelete(name: string) {
  dialog.warning({
    title: "Delete Bucket",
    content: `Delete bucket "${name}"? B2 requires the bucket to be empty first.`,
    positiveText: "Delete",
    negativeText: "Cancel",
    onPositiveClick: async () => {
      try {
        await BucketService.DeleteBucket(name);
        message.success(`Deleted ${name}.`);
        await loadBuckets();
      } catch (err) {
        message.error(err instanceof Error ? err.message : String(err));
      }
    },
  });
}

interface EditableCorsRule {
  name: string;
  allowedOriginsText: string;
  allowedOperationsText: string;
  allowedHeadersText: string;
  exposeHeadersText: string;
  maxAgeSeconds: number;
}

const rulesDrawer = reactive({
  open: false,
  bucket: "",
  loading: false,
  savingLifecycle: false,
  savingCors: false,
  error: "",
  lifecycle: [] as LifecycleRule[],
  cors: [] as EditableCorsRule[],
});

function splitCSV(text: string): string[] {
  return text
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
}

async function openRules(bucketName: string) {
  rulesDrawer.bucket = bucketName;
  rulesDrawer.open = true;
  rulesDrawer.loading = true;
  rulesDrawer.error = "";
  try {
    const res = await BucketService.GetBucketRules(bucketName);
    rulesDrawer.lifecycle = (res.lifecycleRules ?? []).map((r) => ({ ...r }));
    rulesDrawer.cors = (res.corsRules ?? []).map((r) => ({
      name: r.name,
      allowedOriginsText: (r.allowedOrigins ?? []).join(", "),
      allowedOperationsText: (r.allowedOperations ?? []).join(", "),
      allowedHeadersText: (r.allowedHeaders ?? []).join(", "),
      exposeHeadersText: (r.exposeHeaders ?? []).join(", "),
      maxAgeSeconds: r.maxAgeSeconds ?? 3600,
    }));
  } catch (err) {
    rulesDrawer.error = err instanceof Error ? err.message : String(err);
  } finally {
    rulesDrawer.loading = false;
  }
}

function addLifecycleRule() {
  rulesDrawer.lifecycle.push({
    prefix: "",
    daysNewUntilHidden: 0,
    daysHiddenUntilDeleted: 0,
    daysUnfinishedUntilCanceled: 7,
  });
}

function addUnfinishedPreset() {
  rulesDrawer.lifecycle.push({
    prefix: "",
    daysNewUntilHidden: 0,
    daysHiddenUntilDeleted: 0,
    daysUnfinishedUntilCanceled: 7,
  });
}

function addCorsRule() {
  rulesDrawer.cors.push({
    name: "web-read",
    allowedOriginsText: "https://example.com",
    allowedOperationsText: "b2_download_file_by_name, b2_download_file_by_id",
    allowedHeadersText: "*",
    exposeHeadersText: "",
    maxAgeSeconds: 3600,
  });
}

async function doSaveLifecycleRules() {
  rulesDrawer.savingLifecycle = true;
  rulesDrawer.error = "";
  try {
    await BucketService.UpdateLifecycleRules(rulesDrawer.bucket, rulesDrawer.lifecycle);
    message.success(`Saved lifecycle rules for ${rulesDrawer.bucket}.`);
  } catch (err) {
    rulesDrawer.error = err instanceof Error ? err.message : String(err);
  } finally {
    rulesDrawer.savingLifecycle = false;
  }
}

function saveLifecycleRules() {
  const hasDestructive = rulesDrawer.lifecycle.some(
    (r) => r.daysNewUntilHidden > 0 || r.daysHiddenUntilDeleted > 0,
  );
  if (hasDestructive) {
    dialog.warning({
      title: "Confirm Lifecycle Rules",
      content: `These lifecycle rules will automatically hide or delete files in "${rulesDrawer.bucket}". Save anyway?`,
      positiveText: "Save Rules",
      negativeText: "Cancel",
      onPositiveClick: doSaveLifecycleRules,
    });
    return;
  }
  void doSaveLifecycleRules();
}

async function saveCorsRules() {
  rulesDrawer.savingCors = true;
  rulesDrawer.error = "";
  try {
    await BucketService.UpdateCORSRules(
      rulesDrawer.bucket,
      rulesDrawer.cors.map((r) => ({
        name: r.name,
        allowedOrigins: splitCSV(r.allowedOriginsText),
        allowedOperations: splitCSV(r.allowedOperationsText),
        allowedHeaders: splitCSV(r.allowedHeadersText),
        exposeHeaders: splitCSV(r.exposeHeadersText),
        maxAgeSeconds: r.maxAgeSeconds || 0,
      })),
    );
    message.success(`Saved CORS rules for ${rulesDrawer.bucket}.`);
  } catch (err) {
    rulesDrawer.error = err instanceof Error ? err.message : String(err);
  } finally {
    rulesDrawer.savingCors = false;
  }
}

onMounted(loadBuckets);
</script>
