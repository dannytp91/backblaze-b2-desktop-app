import { defineStore } from "pinia";
import { computed, ref } from "vue";
import * as FileService from "../../bindings/b2desktop/internal/b2svc/fileservice";
import type { ObjectItem } from "../../bindings/b2desktop/internal/b2client/models";
import { filterObjectsByFormat, type FormatCategory } from "../utils/formatFilter";

export const DEFAULT_PAGE_SIZE = 200;

export const useBrowserStore = defineStore("browser", () => {
  const bucket = ref("");
  const prefix = ref("");
  const items = ref<ObjectItem[]>([]);
  const nextCursor = ref("");
  const formatFilter = ref<FormatCategory>("All");
  const loading = ref(false);
  const error = ref("");

  const filteredItems = computed(() =>
    filterObjectsByFormat(items.value, formatFilter.value),
  );

  const totalFileCount = computed(
    () => items.value.filter((i) => !i.isFolder).length,
  );

  const matchingFileCount = computed(
    () => filteredItems.value.filter((i) => !i.isFolder).length,
  );

  const hasMore = computed(() => nextCursor.value !== "");

  async function loadPrefix(targetBucket: string, targetPrefix = "", limit = DEFAULT_PAGE_SIZE) {
    bucket.value = targetBucket;
    prefix.value = targetPrefix;
    items.value = [];
    nextCursor.value = "";
    loading.value = true;
    error.value = "";
    try {
      const res = await FileService.ListObjects(targetBucket, targetPrefix, "", limit);
      items.value = res.items ?? [];
      nextCursor.value = res.nextCursor ?? "";
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err);
    } finally {
      loading.value = false;
    }
  }

  async function loadMore(limit = DEFAULT_PAGE_SIZE) {
    if (!nextCursor.value || loading.value || !bucket.value) {
      return;
    }
    loading.value = true;
    error.value = "";
    try {
      const res = await FileService.ListObjects(
        bucket.value,
        prefix.value,
        nextCursor.value,
        limit,
      );
      items.value = [...items.value, ...(res.items ?? [])];
      nextCursor.value = res.nextCursor ?? "";
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err);
    } finally {
      loading.value = false;
    }
  }

  function setFilter(category: FormatCategory) {
    formatFilter.value = category;
  }

  return {
    bucket,
    prefix,
    items,
    nextCursor,
    formatFilter,
    loading,
    error,
    filteredItems,
    totalFileCount,
    matchingFileCount,
    hasMore,
    loadPrefix,
    loadMore,
    setFilter,
  };
});
