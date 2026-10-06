<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { NAlert, NButton, NInput, NSpace, NTag, useMessage } from 'naive-ui'
import { CircleAlert, KeyRound } from '@lucide/vue'

import { changeOwnPassword } from '../api/client'
import { useAuthStore } from '../stores/auth'

const { t } = useI18n()
const auth = useAuthStore()
const message = useMessage()

const form = reactive({ current: '', next: '', confirm: '' })
const submitting = ref(false)
const validationError = ref('')

const roleName = computed(() => auth.user?.role ?? '')
const permissions = computed(() => auth.user?.permissions ?? [])

/**
 * Validated here as well as on the server.
 *
 * The duplication is deliberate and one-sided: this copy is for a fast, specific
 * message, while the server's copy is the one that actually decides. Anything the
 * browser misses is still refused there.
 */
function validate(): string {
  if (!form.current || !form.next) return t('settings.required')
  if (form.next.length < 10) return t('settings.tooShort')
  if (form.next !== form.confirm) return t('settings.mismatch')
  if (form.next === form.current) return t('settings.sameAsCurrent')
  return ''
}

async function submit(): Promise<void> {
  validationError.value = validate()
  if (validationError.value) return

  submitting.value = true
  try {
    await changeOwnPassword(form.current, form.next)
    // The server rotated the session cookie as part of the change, so this tab
    // stays signed in while every other device has been signed out.
    form.current = ''
    form.next = ''
    form.confirm = ''
    message.success(t('settings.changed'))
  } catch (error) {
    validationError.value = error instanceof Error ? error.message : String(error)
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <n-space vertical :size="16">
    <n-alert type="info" :show-icon="true" :bordered="true">
      <template #icon><CircleAlert :size="16" :stroke-width="2" /></template>
      {{ t('settings.pending') }}
    </n-alert>

    <div class="grid2">
      <div class="card">
        <header>
          <b>{{ t('settings.changePassword') }}</b>
          <KeyRound :size="15" :stroke-width="2" class="faint" />
        </header>
        <div class="body">
          <p class="hint">{{ t('settings.changePasswordHint') }}</p>

          <n-space vertical :size="12">
            <label class="field">
              {{ t('settings.currentPassword') }}
              <n-input
                v-model:value="form.current"
                type="password"
                size="small"
                show-password-on="click"
              />
            </label>
            <label class="field">
              {{ t('settings.newPassword') }}
              <n-input
                v-model:value="form.next"
                type="password"
                size="small"
                show-password-on="click"
              />
            </label>
            <label class="field">
              {{ t('settings.confirmPassword') }}
              <n-input
                v-model:value="form.confirm"
                type="password"
                size="small"
                show-password-on="click"
              />
            </label>

            <div class="faint" style="font-size: 11.5px">{{ t('users.passwordPolicy') }}</div>
            <div v-if="validationError" class="error">{{ validationError }}</div>

            <n-button size="small" type="primary" :loading="submitting" @click="submit">
              {{ submitting ? t('settings.submitting') : t('settings.submit') }}
            </n-button>
          </n-space>
        </div>
      </div>

      <div class="card">
        <header><b>{{ t('settings.accountInfo') }}</b></header>
        <div class="body">
          <div class="row">
            <span class="faint">{{ t('users.username') }}</span>
            <b>{{ auth.user?.username }}</b>
          </div>
          <div class="row">
            <span class="faint">{{ t('settings.roleIs') }}</span>
            <n-tag size="small" :bordered="false">{{ roleName }}</n-tag>
          </div>
          <div class="row">
            <span class="faint">{{ t('settings.permissionsAre') }}</span>
            <span class="faint">{{ permissions.length }}</span>
          </div>
          <div class="permlist">
            <span v-for="perm in permissions" :key="perm" class="mono">{{ perm }}</span>
          </div>
          <div v-if="auth.user && !auth.user.all_instances" class="row">
            <span class="faint">{{ t('users.scopedTo') }}</span>
            <span class="mono">{{ auth.user.instances.join(', ') }}</span>
          </div>
        </div>
      </div>
    </div>
  </n-space>
</template>

<style scoped>
.grid2 {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 16px;
  align-items: start;
}

.hint {
  margin: 0 0 14px;
  font-size: 12px;
  color: var(--text-2);
  line-height: 1.7;
}

.field {
  display: flex;
  flex-direction: column;
  gap: 5px;
  font-size: 11.5px;
  color: var(--text-2);
}

.error {
  font-size: 12px;
  color: var(--bad);
}

.row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 7px 0;
  font-size: 12.5px;
  border-bottom: 1px solid var(--border);
}

.row:last-of-type {
  border-bottom: 0;
}

.permlist {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 10px;
}

.permlist span {
  font-size: 11px;
  padding: 2px 7px;
  border: 1px solid var(--border);
  border-radius: 2px;
  color: var(--text-2);
}

@media (max-width: 1000px) {
  .grid2 {
    grid-template-columns: 1fr;
  }
}
</style>
