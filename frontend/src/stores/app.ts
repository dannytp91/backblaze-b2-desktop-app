import { defineStore } from "pinia";
import { ref } from "vue";
import { Events } from "@wailsio/runtime";
import * as DbService from "../../bindings/b2desktop/internal/b2svc/dbservice";
import type { DbStatusDTO } from "../../bindings/b2desktop/internal/b2svc/models";

export const useAppStore = defineStore("app", () => {
  const initialized = ref(false);
  const connected = ref(false);
  const everConnected = ref(false);
  const dbError = ref("");
  let subscribed = false;

  function applyStatus(st: DbStatusDTO) {
    connected.value = st.connected || st.status === "connected";
    if (connected.value) {
      everConnected.value = true;
    }
    dbError.value = st.error || "";
  }

  async function init() {
    if (!subscribed) {
      subscribed = true;
      Events.On("db:status", (ev: { data?: DbStatusDTO }) => {
        if (ev?.data) {
          applyStatus(ev.data);
        }
      });
    }
    try {
      const st = await DbService.Status();
      applyStatus(st);
    } catch (err) {
      connected.value = false;
      dbError.value = err instanceof Error ? err.message : String(err);
    } finally {
      initialized.value = true;
    }
  }

  return {
    initialized,
    connected,
    everConnected,
    dbError,
    init,
    applyStatus,
  };
});
