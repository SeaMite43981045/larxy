<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { NAlert, NButton, NCard, NForm, NFormItem, NInput, NSelect, NSpace, NText } from 'naive-ui'

import { ApiError } from '../api/client'
import { useAuthStore } from '../stores/auth'
import { setLocale, type AppLocale } from '../i18n'

const { t, locale } = useI18n()
const auth = useAuthStore()
const route = useRoute()
const router = useRouter()

const username = ref('')
const password = ref('')
const submitting = ref(false)
const errorMessage = ref('')

const localeOptions = [
  { label: '简体中文', value: 'zh-CN' },
  { label: 'English', value: 'en-US' },
]

const currentLocale = computed({
  get: () => locale.value,
  set: (value: string) => setLocale(value as AppLocale),
})

async function handleSubmit(): Promise<void> {
  errorMessage.value = ''
  if (username.value === '' || password.value === '') {
    errorMessage.value = t('auth.required')
    return
  }

  submitting.value = true
  try {
    await auth.signIn(username.value, password.value)
    // Return the user to whatever they originally asked for.
    const redirect = typeof route.query.redirect === 'string' ? route.query.redirect : '/'
    await router.replace(redirect)
  } catch (error) {
    errorMessage.value = error instanceof ApiError ? error.message : t('auth.failed')
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <div class="page">
    <n-card class="card" :title="t('auth.signInTitle')">
      <template #header-extra>
        <n-select
          v-model:value="currentLocale"
          :options="localeOptions"
          size="small"
          style="width: 132px"
          :aria-label="t('common.language')"
        />
      </template>

      <n-space vertical :size="16">
        <n-text depth="3">{{ t('auth.signInSubtitle') }}</n-text>

        <n-alert v-if="errorMessage" type="error" :show-icon="true">
          {{ errorMessage }}
        </n-alert>

        <n-form :show-label="true" @submit.prevent>
          <n-form-item :label="t('auth.username')" path="username">
            <n-input
              v-model:value="username"
              :placeholder="t('auth.usernamePlaceholder')"
              autocomplete="username"
              :disabled="submitting"
              @keyup.enter="handleSubmit"
            />
          </n-form-item>
          <n-form-item :label="t('auth.password')" path="password">
            <n-input
              v-model:value="password"
              type="password"
              show-password-on="click"
              :placeholder="t('auth.passwordPlaceholder')"
              autocomplete="current-password"
              :disabled="submitting"
              @keyup.enter="handleSubmit"
            />
          </n-form-item>
          <n-button type="primary" block :loading="submitting" @click="handleSubmit">
            {{ submitting ? t('auth.submitting') : t('auth.submit') }}
          </n-button>
        </n-form>
      </n-space>
    </n-card>
  </div>
</template>

<style scoped>
.page {
  min-height: 100%;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
}

.card {
  width: 100%;
  max-width: 420px;
}
</style>
