import { defineStore } from "pinia";
import { computed, ref } from "vue";
import * as AuthService from "../../bindings/b2desktop/internal/b2svc/authservice";
import type {
  AccountDTO,
  AccountSessionResult,
  AddAccountRequest,
} from "../../bindings/b2desktop/internal/b2svc/models";

export const useAccountsStore = defineStore("accounts", () => {
  const accounts = ref<AccountDTO[]>([]);
  const loading = ref(false);
  const error = ref("");

  const activeAccount = computed(() => accounts.value.find((a) => a.isActive) ?? null);

  async function loadAccounts() {
    loading.value = true;
    error.value = "";
    try {
      accounts.value = (await AuthService.ListAccounts()) ?? [];
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err);
    } finally {
      loading.value = false;
    }
  }

  async function addAccount(req: AddAccountRequest): Promise<AccountDTO> {
    error.value = "";
    const created = await AuthService.AddAccount(req);
    await loadAccounts();
    return created;
  }

  async function setActiveAccount(id: string): Promise<AccountSessionResult> {
    error.value = "";
    const res = await AuthService.SetActiveAccount(id);
    if (!res.credentialsMissing) {
      await loadAccounts();
    }
    return res;
  }

  async function reauthenticate(id: string, keyId: string, appKey: string) {
    error.value = "";
    await AuthService.ReauthenticateAccount(id, keyId, appKey);
    await loadAccounts();
  }

  async function removeAccount(id: string) {
    error.value = "";
    await AuthService.RemoveAccount(id);
    await loadAccounts();
  }

  return {
    accounts,
    activeAccount,
    loading,
    error,
    loadAccounts,
    addAccount,
    setActiveAccount,
    reauthenticate,
    removeAccount,
  };
});
