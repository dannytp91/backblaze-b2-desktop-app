import { createRouter, createWebHashHistory } from "vue-router";
import { useAppStore } from "../stores/app";
import DbSetupView from "../views/DbSetupView.vue";
import AccountsView from "../views/AccountsView.vue";
import BucketsView from "../views/BucketsView.vue";
import BrowserView from "../views/BrowserView.vue";
import TransfersView from "../views/TransfersView.vue";
import SearchView from "../views/SearchView.vue";
import KeysView from "../views/KeysView.vue";
import DiagnosticsView from "../views/DiagnosticsView.vue";

const router = createRouter({
  history: createWebHashHistory(),
  routes: [
    { path: "/", redirect: "/accounts" },
    { path: "/db-setup", name: "db-setup", component: DbSetupView },
    { path: "/accounts", name: "accounts", component: AccountsView },
    { path: "/buckets", name: "buckets", component: BucketsView },
    { path: "/browser/:bucket", name: "browser", component: BrowserView, props: true },
    { path: "/search", name: "search", component: SearchView },
    { path: "/transfers", name: "transfers", component: TransfersView },
    { path: "/keys", name: "keys", component: KeysView },
    { path: "/diagnostics", name: "diagnostics", component: DiagnosticsView },
  ],
});

router.beforeEach(async (to) => {
  const appStore = useAppStore();
  if (!appStore.initialized) {
    await appStore.init();
  }
  // Only redirect to /db-setup when PostgreSQL was never connected at launch.
  if (!appStore.everConnected && to.name !== "db-setup") {
    return { name: "db-setup" };
  }
  return true;
});

export default router;
