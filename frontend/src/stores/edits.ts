import { defineStore } from "pinia";
import { computed, ref } from "vue";
import { Events } from "@wailsio/runtime";
import * as EditService from "../../bindings/b2desktop/internal/b2svc/editservice";
import type { EditSessionDTO } from "../../bindings/b2desktop/internal/b2svc/models";

export const useEditsStore = defineStore("edits", () => {
  const sessions = ref<EditSessionDTO[]>([]);
  let subscribed = false;

  const dirtySessions = computed(() => sessions.value.filter((s) => s.dirty));

  function applyUpdate(dto: EditSessionDTO) {
    if (dto.status === "closed") {
      sessions.value = sessions.value.filter((s) => s.id !== dto.id);
      return;
    }
    const idx = sessions.value.findIndex((s) => s.id === dto.id);
    if (idx >= 0) {
      sessions.value.splice(idx, 1, dto);
    } else {
      sessions.value = [dto, ...sessions.value];
    }
  }

  function subscribe() {
    if (subscribed) return;
    subscribed = true;
    Events.On("edit:changed", (ev: { data?: EditSessionDTO }) => {
      if (ev?.data) {
        applyUpdate(ev.data);
      }
    });
  }

  async function openForEdit(bucket: string, key: string, fileId: string) {
    subscribe();
    const dto = await EditService.OpenForEdit(bucket, key, fileId);
    applyUpdate(dto);
    return dto;
  }

  async function reupload(sessionId: string, force = false) {
    const dto = await EditService.ReuploadEdited(sessionId, force);
    applyUpdate(dto);
    return dto;
  }

  async function closeSession(sessionId: string) {
    await EditService.CloseEditSession(sessionId);
    sessions.value = sessions.value.filter((s) => s.id !== sessionId);
  }

  return {
    sessions,
    dirtySessions,
    subscribe,
    applyUpdate,
    openForEdit,
    reupload,
    closeSession,
  };
});
