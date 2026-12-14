<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { MAlert, MButton, MCard, MDialog, MEmptyState, MIconButton, MTable, useToast } from '@m3ui-vue/m3ui-vue'
import { api, ApiError } from '../api'
import type { Attachment } from '../types'
import { fmtBytes, fmtRelative } from '../format'
import { canWrite, state } from '../store'

const toast = useToast()
const files = ref<Attachment[]>([])
const loading = ref(true)
const uploading = ref(false)
const error = ref('')
const toDelete = ref<Attachment | null>(null)
const deleting = ref(false)
const picker = ref<HTMLInputElement | null>(null)

const rows = computed<Record<string, unknown>[]>(() =>
  files.value.map((f) => ({ ...f })),
)
const columns = [
  { key: 'filename', label: 'File', sortable: true, priority: 1 },
  { key: 'size', label: 'Size', width: '110px', align: 'right' as const, priority: 2 },
  { key: 'sha256', label: 'SHA256', width: '200px' },
  { key: 'created_at', label: 'Uploaded', width: '150px' },
]

async function load() {
  loading.value = true
  try {
    const resp = await api.get<{ attachments: Attachment[] }>('/api/v1/attachments')
    files.value = resp.attachments ?? []
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : String(err)
  } finally {
    loading.value = false
  }
}
onMounted(load)

async function upload(list: FileList | null) {
  if (!list || !list.length) return
  uploading.value = true
  error.value = ''
  let ok = 0
  for (const file of Array.from(list)) {
    const fd = new FormData()
    fd.append('file', file, file.name)
    try {
      await api.upload('/api/v1/attachments', fd)
      ok++
    } catch (err) {
      error.value = `${file.name}: ${err instanceof ApiError ? err.message : String(err)}`
    }
  }
  if (ok) toast.success(`${ok} file(s) uploaded`)
  uploading.value = false
  await load()
}

async function remove() {
  if (!toDelete.value) return
  deleting.value = true
  try {
    await api.del('/api/v1/attachments/' + toDelete.value.id)
    toast.success('Attachment deleted')
    toDelete.value = null
    await load()
  } catch (err) {
    error.value =
      err instanceof ApiError && err.status === 409
        ? 'This attachment is used by a pipeline; remove it from the pipeline first.'
        : err instanceof ApiError
          ? err.message
          : String(err)
    toDelete.value = null
  } finally {
    deleting.value = false
  }
}
</script>

<template>
  <div class="page">
    <div class="page-header">
      <div>
        <h1 class="page-title">Attachments</h1>
        <p class="muted mt-1 text-sm">
          Kernel configs, patches, scripts — content-addressed and placed in the workspace before a build.
        </p>
      </div>
      <div class="row">
        <input ref="picker" type="file" multiple class="hidden" @change="upload(($event.target as HTMLInputElement).files)" />
        <MButton
          v-if="canWrite(state.user?.role)"
          variant="filled"
          icon="upload"
          :loading="uploading"
          @click="picker?.click()"
        >
          Upload files
        </MButton>
      </div>
    </div>

    <MAlert v-if="error" type="error" :title="error" closeable class="mb-4" @close="error = ''" />

    <MCard variant="outlined">
      <MTable
        mobile-layout="priority"
        v-if="rows.length"
        :columns="columns"
        :rows="rows"
        row-key="id"
        :loading="loading"
        searchable
      >
        <template #cell-filename="{ row }">
          <span class="mono font-medium">{{ row.filename }}</span>
        </template>
        <template #cell-size="{ row }">
          <span class="text-sm">{{ fmtBytes(Number(row.size)) }}</span>
        </template>
        <template #cell-sha256="{ row }">
          <span class="mono text-xs" :title="String(row.sha256)">{{ String(row.sha256).slice(0, 20) }}…</span>
        </template>
        <template #cell-created_at="{ row }">
          <span class="text-sm">{{ fmtRelative(String(row.created_at)) }}</span>
        </template>
        <template #row-actions="{ row }">
          <div class="flex items-center gap-1">
            <MIconButton
              icon="download"
              label="Download"
              :href="`/api/v1/attachments/${row.id}/download`"
              target="_blank"
            />
            <MIconButton icon="delete" label="Delete" @click.stop="toDelete = row as unknown as Attachment" />
          </div>
        </template>
      </MTable>
      <MEmptyState
        v-else-if="!loading"
        icon="attach_file"
        title="No attachments"
        description="Upload files to reuse them across pipelines."
      >
        <template #actions>
          <MButton variant="tonal" icon="upload" @click="picker?.click()">Upload a file</MButton>
        </template>
      </MEmptyState>
    </MCard>

    <MDialog :model-value="Boolean(toDelete)" title="Delete attachment?" @update:model-value="toDelete = null">
      <p class="text-sm">Delete <strong>{{ toDelete?.filename }}</strong>? This cannot be undone.</p>
      <template #actions>
        <MButton variant="text" @click="toDelete = null">Cancel</MButton>
        <MButton variant="filled" color="error" :loading="deleting" @click="remove">Delete</MButton>
      </template>
    </MDialog>
  </div>
</template>
