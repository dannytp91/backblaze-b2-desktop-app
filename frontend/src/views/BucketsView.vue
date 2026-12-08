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

    <n-alert type="info" title="Application Keys &amp; Bucket CORS">
      Stage 1 focuses on core data-plane operations via <code>blazer/b2</code>. Manage Application Keys and CORS rules in the
      <n-button text type="primary" @click="openWebConsole">Backblaze B2 Web Console</n-button>.
    </n-alert>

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
import { Browser } from "@wailsio/runtime";
import * as BucketService from "../../bindings/b2desktop/internal/b2svc/bucketservice";
import type { BucketInfo } from "../../bindings/b2desktop/internal/b2client/models";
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
    width: 280,
    render(row) {
      const nextType = row.type === "allPublic" ? "allPrivate" : "allPublic";
      return h(NSpace, {}, {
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

function openWebConsole() {
  Browser.OpenURL("https://secure.backblaze.com/b2_buckets.htm");
}

onMounted(loadBuckets);
</script>
