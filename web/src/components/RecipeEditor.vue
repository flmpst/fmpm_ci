<script setup lang="ts">
import { computed, ref } from 'vue'

const props = defineProps<{ modelValue: string; readonly?: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [string] }>()

const area = ref<HTMLElement | null>(null)
const gutter = ref<HTMLElement | null>(null)
const input = ref<HTMLTextAreaElement | null>(null)

const lines = computed(() => Math.max(props.modelValue.split('\n').length, 1))
const lineNumbers = computed(() => Array.from({ length: lines.value }, (_, i) => i + 1))

const escapeHtml = (s: string) =>
  s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')

function highlightLine(raw: string): string {
  // Comments start outside strings.
  let code = raw
  let comment = ''
  let inString = false
  let quote = ''
  for (let i = 0; i < raw.length; i++) {
    const ch = raw[i]
    if (inString) {
      if (ch === '\\') i++
      else if (ch === quote) inString = false
      continue
    }
    if (ch === '"' || ch === "'") {
      inString = true
      quote = ch
    } else if (ch === '#') {
      code = raw.slice(0, i)
      comment = raw.slice(i)
      break
    }
  }

  const section = /^\s*\[\[?[\w.\-"' ]+\]\]?\s*$/.test(code)
  if (section) return `<span class="toml-section">${escapeHtml(code)}</span>${escapeHtml(comment)}`

  const m = code.match(/^(\s*)([A-Za-z0-9_."\-]+)(\s*=\s*)(.*)$/)
  let out = ''
  if (m) {
    out += escapeHtml(m[1]) + `<span class="toml-key">${escapeHtml(m[2])}</span>` + escapeHtml(m[3])
    out += highlightValue(m[4])
  } else {
    out += highlightValue(code)
  }
  if (comment) out += `<span class="toml-comment">${escapeHtml(comment)}</span>`
  return out
}

function highlightValue(v: string): string {
  // Strings (possibly multiline content already split by line).
  const re = /("""[\s\S]*?"""|'''[\s\S]*?'''|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*')/g
  let out = ''
  let last = 0
  let m: RegExpExecArray | null
  while ((m = re.exec(v)) !== null) {
    out += colorBare(v.slice(last, m.index))
    out += `<span class="toml-string">${escapeHtml(m[1])}</span>`
    last = m.index + m[1].length
  }
  out += colorBare(v.slice(last))
  return out
}

function colorBare(v: string): string {
  return escapeHtml(v)
    .replace(/\b(true|false)\b/g, '<span class="toml-bool">$1</span>')
    .replace(/(^|[\s,[])(-?\d+(?:\.\d+)?)(?=$|[\s,\]])/g, '$1<span class="toml-number">$2</span>')
}

const highlighted = computed(() => props.modelValue.split('\n').map(highlightLine).join('\n'))

function onInput(ev: Event) {
  emit('update:modelValue', (ev.target as HTMLTextAreaElement).value)
}

function onScroll() {
  if (gutter.value && input.value) gutter.value.scrollTop = input.value.scrollTop
  if (area.value && input.value) area.value.scrollTop = input.value.scrollTop
}

function insertTab(ev: KeyboardEvent) {
  if (ev.key !== 'Tab') return
  ev.preventDefault()
  const el = ev.target as HTMLTextAreaElement
  const start = el.selectionStart
  const end = el.selectionEnd
  const value = el.value
  const next = value.slice(0, start) + '  ' + value.slice(end)
  emit('update:modelValue', next)
  requestAnimationFrame(() => {
    el.selectionStart = el.selectionEnd = start + 2
  })
}
</script>

<template>
  <div class="editor-shell">
    <div ref="gutter" class="editor-gutter">
      <div v-for="n in lineNumbers" :key="n">{{ n }}</div>
    </div>
    <div ref="area" class="editor-area">
      <pre class="editor-highlight" v-html="highlighted"></pre>
      <textarea
        ref="input"
        class="editor-input"
        spellcheck="false"
        autocapitalize="off"
        autocomplete="off"
        :readonly="readonly"
        :value="modelValue"
        @input="onInput"
        @scroll="onScroll"
        @keydown="insertTab"
      ></textarea>
    </div>
  </div>
</template>
