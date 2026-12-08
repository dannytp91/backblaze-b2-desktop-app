<template>
  <n-space vertical :size="16" style="max-width: 680px">
    <n-h2 style="margin: 0">PostgreSQL Setup</n-h2>
    <n-alert type="info" title="Start local PostgreSQL 19 with Docker Compose">
      Run the following command in the project directory, then click <strong>Test &amp; Connect</strong>:
      <pre style="margin: 8px 0 0; padding: 8px; background: #f4f4f6; border-radius: 4px">docker compose up -d</pre>
    </n-alert>

    <n-card title="Connection Settings">
      <n-form label-placement="top">
        <n-form-item label="PostgreSQL DSN">
          <n-input
            v-model:value="dsn"
            placeholder="postgres://b2desktop:b2desktop@localhost:5432/b2desktop?sslmode=disable"
          />
        </n-form-item>
        <n-space>
          <n-button :loading="testing" @click="onTest">Test Connection</n-button>
          <n-button type="primary" :loading="connecting" @click="onConnectAndSave">
            Test &amp; Connect
          </n-button>
        </n-space>
      </n-form>

      <n-alert v-if="errorMsg" type="error" style="margin-top: 12px">
        {{ errorMsg }}
      </n-alert>
      <n-alert v-if="successMsg" type="success" style="margin-top: 12px">
        {{ successMsg }}
      </n-alert>
    </n-card>
  </n-space>
</template>

<script setup lang="ts">
import { onMounted, ref } from "vue";
import { useRouter } from "vue-router";
import * as DbService from "../../bindings/b2desktop/internal/b2svc/dbservice";
import { useAppStore } from "../stores/app";
import { useAccountsStore } from "../stores/accounts";

const router = useRouter();
const appStore = useAppStore();
const accountsStore = useAccountsStore();

const dsn = ref("");
const testing = ref(false);
const connecting = ref(false);
const errorMsg = ref("");
const successMsg = ref("");

onMounted(async () => {
  try {
    dsn.value = await DbService.CurrentDSN();
  } catch {
    dsn.value = "postgres://b2desktop:b2desktop@localhost:5432/b2desktop?sslmode=disable";
  }
});

async function onTest() {
  errorMsg.value = "";
  successMsg.value = "";
  testing.value = true;
  try {
    await DbService.TestConnection(dsn.value);
    successMsg.value = "Connection succeeded.";
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : String(err);
  } finally {
    testing.value = false;
  }
}

async function onConnectAndSave() {
  errorMsg.value = "";
  successMsg.value = "";
  connecting.value = true;
  try {
    await DbService.ConnectAndSave(dsn.value);
    const st = await DbService.Status();
    appStore.applyStatus(st);
    await accountsStore.loadAccounts();
    successMsg.value = "Connected and migrations applied.";
    await router.push("/accounts");
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : String(err);
  } finally {
    connecting.value = false;
  }
}
</script>
