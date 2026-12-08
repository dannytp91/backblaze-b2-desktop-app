<template>
  <n-space vertical :size="16" style="max-width: 820px">
    <n-h2 style="margin: 0">Backblaze B2 Accounts</n-h2>

    <n-card title="Add Account">
      <n-form label-placement="top">
        <n-grid :cols="2" :x-gap="12">
          <n-form-item-gi label="Account Label">
            <n-input v-model:value="form.label" placeholder="e.g. Personal Archive" />
          </n-form-item-gi>
          <n-form-item-gi label="Key ID">
            <n-input v-model:value="form.keyId" placeholder="005..." />
          </n-form-item-gi>
          <n-form-item-gi label="Application Key" :span="2">
            <n-input
              v-model:value="form.appKey"
              type="password"
              show-password-on="click"
              placeholder="Stored exclusively in macOS Keychain"
            />
          </n-form-item-gi>
          <n-form-item-gi :span="2">
            <n-checkbox v-model:checked="form.isRestricted">
              Bucket-restricted key (lacks listBuckets permission)
            </n-checkbox>
          </n-form-item-gi>
          <n-form-item-gi v-if="form.isRestricted" label="Default Bucket Name" :span="2">
            <n-input v-model:value="form.defaultBucket" placeholder="Exact B2 bucket name" />
          </n-form-item-gi>
        </n-grid>
        <n-button type="primary" :loading="submitting" @click="onAdd">Add Account</n-button>
      </n-form>
      <n-alert v-if="formError" type="error" style="margin-top: 12px">{{ formError }}</n-alert>
    </n-card>

    <n-card title="Connected Accounts">
      <n-alert v-if="accountsStore.error" type="error" style="margin-bottom: 12px">
        {{ accountsStore.error }}
      </n-alert>
      <n-empty v-if="!accountsStore.loading && accountsStore.accounts.length === 0" description="No accounts connected yet." />
      <n-list v-else bordered>
        <n-list-item v-for="acct in accountsStore.accounts" :key="acct.id">
          <template #suffix>
            <n-space>
              <n-button
                v-if="!acct.isActive"
                size="small"
                type="primary"
                @click="onActivate(acct.id)"
              >
                Use Account
              </n-button>
              <n-button
                v-else
                size="small"
                secondary
                @click="router.push('/buckets')"
              >
                Open Buckets
              </n-button>
              <n-button size="small" type="error" quaternary @click="onRemove(acct.id)">
                Remove
              </n-button>
            </n-space>
          </template>
          <n-thing :title="acct.label">
            <template #header-extra>
              <n-tag v-if="acct.isActive" type="success" size="small">Active</n-tag>
              <n-tag v-if="acct.isRestricted" type="warning" size="small" style="margin-left: 6px">
                Restricted: {{ acct.defaultBucket }}
              </n-tag>
            </template>
            Key ID ending in <code>…{{ acct.keyIdHint }}</code>
          </n-thing>
        </n-list-item>
      </n-list>
    </n-card>

    <n-modal
      v-model:show="reauthModal.open"
      preset="card"
      title="Credentials missing from Keychain — re-authenticate"
      style="width: 480px"
    >
      <n-space vertical :size="12">
        <n-text>
          The Keychain entry for <strong>{{ reauthModal.label }}</strong> could not be found.
          Re-enter its B2 credentials below or remove the stale account record.
        </n-text>
        <n-input v-model:value="reauthModal.keyId" placeholder="Key ID" />
        <n-input
          v-model:value="reauthModal.appKey"
          type="password"
          show-password-on="click"
          placeholder="Application Key"
        />
        <n-alert v-if="reauthModal.error" type="error">{{ reauthModal.error }}</n-alert>
        <n-space justify="end">
          <n-button type="error" quaternary @click="onRemoveStale">Remove Account</n-button>
          <n-button type="primary" :loading="reauthModal.saving" @click="onReauthenticate">
            Save Credentials
          </n-button>
        </n-space>
      </n-space>
    </n-modal>
  </n-space>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from "vue";
import { useRouter } from "vue-router";
import { useMessage } from "naive-ui";
import { AddAccountRequest } from "../../bindings/b2desktop/internal/b2svc/models";
import { useAccountsStore } from "../stores/accounts";

const router = useRouter();
const message = useMessage();
const accountsStore = useAccountsStore();

const form = reactive({
  label: "",
  keyId: "",
  appKey: "",
  defaultBucket: "",
  isRestricted: false,
});
const submitting = ref(false);
const formError = ref("");

const reauthModal = reactive({
  open: false,
  accountId: "",
  label: "",
  keyId: "",
  appKey: "",
  saving: false,
  error: "",
});

onMounted(() => {
  accountsStore.loadAccounts();
});

async function onAdd() {
  formError.value = "";
  submitting.value = true;
  try {
    await accountsStore.addAccount(new AddAccountRequest({ ...form }));
    form.label = "";
    form.keyId = "";
    form.appKey = "";
    form.defaultBucket = "";
    form.isRestricted = false;
    message.success("Account connected.");
  } catch (err) {
    formError.value = err instanceof Error ? err.message : String(err);
  } finally {
    submitting.value = false;
  }
}

async function onActivate(id: string) {
  try {
    const res = await accountsStore.setActiveAccount(id);
    if (res.credentialsMissing) {
      reauthModal.accountId = res.account.id;
      reauthModal.label = res.account.label;
      reauthModal.keyId = "";
      reauthModal.appKey = "";
      reauthModal.error = "";
      reauthModal.open = true;
      return;
    }
    message.success(`Switched to ${res.account.label}`);
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err));
  }
}

async function onReauthenticate() {
  reauthModal.error = "";
  reauthModal.saving = true;
  try {
    await accountsStore.reauthenticate(
      reauthModal.accountId,
      reauthModal.keyId,
      reauthModal.appKey,
    );
    reauthModal.open = false;
    message.success("Credentials restored.");
  } catch (err) {
    reauthModal.error = err instanceof Error ? err.message : String(err);
  } finally {
    reauthModal.saving = false;
  }
}

async function onRemoveStale() {
  await onRemove(reauthModal.accountId);
  reauthModal.open = false;
}

async function onRemove(id: string) {
  try {
    await accountsStore.removeAccount(id);
    message.success("Account removed.");
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err));
  }
}
</script>
