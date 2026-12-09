<template>
  <n-space vertical :size="16">
    <n-space align="center" justify="space-between">
      <n-h2 style="margin: 0">SDK Diagnostics</n-h2>
      <n-space>
        <n-button
          v-if="report?.webConsoleUrl"
          size="small"
          secondary
          tag="a"
          :href="report.webConsoleUrl"
          target="_blank"
          rel="noopener noreferrer"
        >
          Open Backblaze Web Console
        </n-button>
        <n-button size="small" :loading="loading" @click="loadReport">Refresh</n-button>
      </n-space>
    </n-space>

    <n-card v-if="report" title="Runtime & SDK Environment" size="small">
      <n-descriptions :column="2" label-placement="left" bordered size="small">
        <n-descriptions-item label="App Version">{{ report.appVersion }}</n-descriptions-item>
        <n-descriptions-item label="B2 Go SDK">
          {{ report.sdkModule }} {{ report.sdkVersion }}
        </n-descriptions-item>
        <n-descriptions-item label="Platform">{{ report.os }} / {{ report.arch }}</n-descriptions-item>
        <n-descriptions-item label="Go Runtime">{{ report.goVersion }}</n-descriptions-item>
        <n-descriptions-item label="OS Keyring">{{ report.keyringBackend }}</n-descriptions-item>
        <n-descriptions-item label="Active Account">
          <span v-if="report.activeAccountLabel">
            {{ report.activeAccountLabel }}
            <n-tag v-if="report.activeAccountScoped" size="tiny" type="warning" style="margin-left: 6px">
              Bucket-scoped
            </n-tag>
          </span>
          <n-text v-else depth="3">None</n-text>
        </n-descriptions-item>
      </n-descriptions>
    </n-card>

    <n-card v-if="report" title="blazer/b2 Capabilities & Workarounds" size="small">
      <n-data-table
        :columns="columns"
        :data="report.capabilities"
        :row-key="(row: SDKCapabilityDTO) => row.feature"
        :bordered="true"
        size="small"
      />
    </n-card>
  </n-space>
</template>

<script setup lang="ts">
import { h, onMounted, ref } from "vue";
import { NTag, type DataTableColumns } from "naive-ui";
import * as DiagnosticsService from "../../bindings/b2desktop/internal/b2svc/diagnosticsservice";
import type {
  DiagnosticsReportDTO,
  SDKCapabilityDTO,
} from "../../bindings/b2desktop/internal/b2svc/models";

const report = ref<DiagnosticsReportDTO | null>(null);
const loading = ref(false);

const columns: DataTableColumns<SDKCapabilityDTO> = [
  { title: "Capability", key: "feature", width: 240 },
  {
    title: "Status",
    key: "status",
    width: 130,
    render(row) {
      const map: Record<string, { type: "success" | "warning" | "info"; label: string }> = {
        supported: { type: "success", label: "Supported" },
        workaround: { type: "warning", label: "Workaround" },
        console: { type: "info", label: "Web Console" },
      };
      const cfg = map[row.status] ?? { type: "info", label: row.status };
      return h(NTag, { size: "small", type: cfg.type }, { default: () => cfg.label });
    },
  },
  { title: "Evaluation Notes", key: "notes" },
];

async function loadReport() {
  loading.value = true;
  try {
    report.value = await DiagnosticsService.GetReport();
  } finally {
    loading.value = false;
  }
}

onMounted(loadReport);
</script>
