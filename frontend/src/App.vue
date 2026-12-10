<template>
  <n-config-provider>
    <n-message-provider>
      <n-dialog-provider>
        <n-layout has-sider style="height: 100vh">
          <n-layout-sider
            bordered
            :width="210"
            content-style="padding: 16px 12px; display: flex; flex-direction: column; gap: 12px;"
          >
            <div style="font-weight: 700; font-size: 16px; padding: 0 8px">
              B2 Desktop
            </div>
            <n-menu :value="activeMenuKey" :options="menuOptions" @update:value="onMenuSelect" />
            <div style="margin-top: auto; padding: 8px; font-size: 12px; color: #666">
              <div>
                DB:
                <n-tag size="small" :type="appStore.connected ? 'success' : 'error'">
                  {{ appStore.connected ? "Connected" : "Disconnected" }}
                </n-tag>
              </div>
              <div v-if="accountsStore.activeAccount" style="margin-top: 6px">
                Account: <strong>{{ accountsStore.activeAccount.label }}</strong>
              </div>
            </div>
          </n-layout-sider>

          <n-layout>
            <n-alert
              v-if="appStore.everConnected && !appStore.connected"
              type="warning"
              title="PostgreSQL disconnected"
              style="border-radius: 0"
            >
              <n-space align="center" justify="space-between">
                <span>{{ appStore.dbError || "Database connection lost. Check PostgreSQL and reconnect." }}</span>
                <n-button size="small" type="warning" @click="router.push('/db-setup')">
                  Reconnect
                </n-button>
              </n-space>
            </n-alert>

            <n-alert
              v-for="sess in editsStore.dirtySessions"
              :key="sess.id"
              type="info"
              style="border-radius: 0"
            >
              <n-space align="center" justify="space-between">
                <span>
                  Modified locally: <strong>{{ sess.bucket }}/{{ sess.objectKey }}</strong>
                </span>
                <n-space size="small">
                  <n-button
                    size="small"
                    type="primary"
                    :loading="sess.status === 'uploading'"
                    @click="onReupload(sess.id, false)"
                  >
                    Re-upload to B2
                  </n-button>
                  <n-button size="small" quaternary @click="editsStore.closeSession(sess.id)">
                    Discard
                  </n-button>
                </n-space>
              </n-space>
            </n-alert>

            <n-modal
              v-model:show="conflictModal.open"
              preset="card"
              title="Remote file changed on B2"
              style="width: 440px"
            >
              <n-space vertical :size="12">
                <n-text>{{ conflictModal.message }}</n-text>
                <n-space justify="end">
                  <n-button @click="conflictModal.open = false">Cancel</n-button>
                  <n-button type="warning" @click="confirmOverwrite">Overwrite Remote</n-button>
                </n-space>
              </n-space>
            </n-modal>

            <n-layout-content content-style="padding: 20px; height: 100%; overflow: auto;">
              <router-view />
            </n-layout-content>
          </n-layout>
        </n-layout>
      </n-dialog-provider>
    </n-message-provider>
  </n-config-provider>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive } from "vue";
import { useRoute, useRouter } from "vue-router";
import type { MenuOption } from "naive-ui";
import { useAppStore } from "./stores/app";
import { useAccountsStore } from "./stores/accounts";
import { useTransfersStore } from "./stores/transfers";
import { useEditsStore } from "./stores/edits";

const route = useRoute();
const router = useRouter();
const appStore = useAppStore();
const accountsStore = useAccountsStore();
const transfersStore = useTransfersStore();
const editsStore = useEditsStore();

const conflictModal = reactive({
  open: false,
  sessionId: "",
  message: "",
});

async function onReupload(sessionId: string, force: boolean) {
  try {
    await editsStore.reupload(sessionId, force);
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err);
    if (!force && msg.includes("fileID mismatch")) {
      conflictModal.sessionId = sessionId;
      conflictModal.message = msg;
      conflictModal.open = true;
    }
  }
}

async function confirmOverwrite() {
  const id = conflictModal.sessionId;
  conflictModal.open = false;
  await onReupload(id, true);
}

const menuOptions: MenuOption[] = [
  { label: "Accounts", key: "/accounts" },
  { label: "Buckets", key: "/buckets" },
  { label: "Search & Tags", key: "/search" },
  { label: "Transfers", key: "/transfers" },
  { label: "App Keys", key: "/keys" },
  { label: "SDK Diagnostics", key: "/diagnostics" },
  { label: "Database Setup", key: "/db-setup" },
];

const activeMenuKey = computed(() => {
  if (route.path.startsWith("/browser")) return "/buckets";
  return route.path;
});

function onMenuSelect(key: string) {
  router.push(key);
}

onMounted(async () => {
  transfersStore.subscribe();
  editsStore.subscribe();
  if (!appStore.initialized) {
    await appStore.init();
  }
  if (appStore.connected) {
    await accountsStore.loadAccounts();
  }
});
</script>
