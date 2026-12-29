<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from '@/composables/useI18n'
import { useBodyScrollLock } from '@/composables/useBodyScrollLock'
import { useDialogA11y } from '@/composables/useDialogA11y'
import DialogCloseButton from '@/components/DialogCloseButton.vue'

// gh / glab 的 Token 登录弹窗：输入主机名（默认官方域名）与 Personal Access Token。
// 令牌只通过 submit 事件交给父组件提交给后端（后端再经 stdin 传给 gh/glab），
// 不写日志、不回显。
const props = defineProps<{
  visible: boolean
  tool: string
  toolName: string
  busy?: boolean
  error?: string
}>()

const emit = defineEmits<{
  (e: 'update:visible', v: boolean): void
  (e: 'submit', payload: { token: string; hostname: string }): void
}>()

const { t } = useI18n()

const open = ref(props.visible)
const hostname = ref('')
const token = ref('')
const localError = ref('')

function defaultHost(tool: string): string {
  return tool === 'glab' ? 'gitlab.com' : 'github.com'
}

watch(
  () => props.visible,
  (v) => {
    open.value = v
    if (v) {
      hostname.value = defaultHost(props.tool)
      token.value = ''
      localError.value = ''
    }
  }
)

useBodyScrollLock(() => open.value)

const panel = ref<HTMLElement | null>(null)
useDialogA11y(() => open.value, panel, {
  onClose: () => {
    if (!props.busy) close()
  }
})

const errText = computed(() => localError.value || props.error || '')
const hintKey = computed(() =>
  props.tool === 'glab' ? 'runtime_token_hint_glab' : 'runtime_token_hint_gh'
)

function close() {
  if (props.busy) return
  open.value = false
  emit('update:visible', false)
}

function submit() {
  if (props.busy) return
  const value = token.value.trim()
  if (!value) {
    localError.value = t('err_tool_token_required', { tool: props.toolName })
    return
  }
  localError.value = ''
  emit('submit', {
    token: value,
    hostname: hostname.value.trim() || defaultHost(props.tool)
  })
}
</script>

<template>
  <Teleport to="body">
    <Transition
      enter-active-class="transition duration-200 ease-out"
      enter-from-class="opacity-0"
      enter-to-class="opacity-100"
      leave-active-class="transition duration-150 ease-in"
      leave-from-class="opacity-100"
      leave-to-class="opacity-0"
    >
      <div v-if="open" class="fixed inset-0 z-50 flex items-center justify-center p-4 backdrop-blur-sm">
        <div class="g-modal-mask" @click="close"></div>
        <div
          ref="panel"
          tabindex="-1"
          role="dialog"
          aria-modal="true"
          :aria-label="t('runtime_token_login_title', { tool: props.toolName })"
          class="relative w-full max-w-md bg-white dark:bg-[#16161B] border border-[#E8E8EC] dark:border-[#2A2A32] rounded-xl shadow-card p-6 outline-none"
        >
          <DialogCloseButton :label="t('dialog_close')" :disabled="props.busy" @close="close" />
          <h3 class="g-dialog-title mb-4">{{ t('runtime_token_login_title', { tool: props.toolName }) }}</h3>

          <label class="block mb-1 text-sm font-medium text-ink dark:text-white">{{ t('runtime_token_host') }}</label>
          <input
            v-model="hostname"
            type="text"
            class="g-input mb-1"
            :placeholder="defaultHost(props.tool)"
            autocomplete="off"
            spellcheck="false"
            :disabled="props.busy"
          />

          <label class="block mt-3 mb-1 text-sm font-medium text-ink dark:text-white">{{ t('runtime_token_value') }}</label>
          <input
            v-model="token"
            type="password"
            class="g-input mb-1"
            :placeholder="t('runtime_token_placeholder')"
            autocomplete="new-password"
            spellcheck="false"
            :disabled="props.busy"
            data-autofocus
            @keydown.enter.prevent="submit"
          />
          <p class="text-xs text-ink-faint dark:text-[#8A8A92] leading-relaxed">{{ t(hintKey) }}</p>

          <p v-if="errText" class="mt-3 text-sm text-danger-ink break-words select-text">{{ errText }}</p>

          <div class="g-dialog-actions">
            <button class="g-btn-secondary" :disabled="props.busy" @click="close">{{ t('confirm_cancel') }}</button>
            <button class="g-btn-secondary" :disabled="props.busy" @click="submit">
              {{ props.busy ? t('runtime_logging_in') : t('runtime_login') }}
            </button>
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>
