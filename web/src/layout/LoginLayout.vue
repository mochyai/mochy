<script setup lang="ts">
import { nextTick, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import logoMochy from '@/assets/logo_mochy.svg?raw'
import { useAuth } from '@/features/auth'
import { isApiClientError } from '@/shared/api/errors'
import { useI18n, type AppLocale, type PlainMessageKey } from '@/shared/i18n'
import { AlertCircle, Eye, EyeOff, Loader2 } from '@/shared/icons'
import { consumeSpaLoginReturn } from '@/shared/lib/loginReturn'
import BrandMark, { type BrandArt } from '@/shared/ui/BrandMark.vue'

const route = useRoute()
const router = useRouter()
const { loginWithPassword } = useAuth()
const { t, locale, setLocalePreference } = useI18n()

const siteMark: BrandArt = {
  svg: logoMochy,
  ground: 'var(--brand-mochy-ground)',
  ink: 'var(--brand-mochy-fg)',
}

const password = ref('')
const showPassword = ref(false)
const submitting = ref(false)
const errorKey = ref<PlainMessageKey | null>(null)
const passwordInputRef = ref<HTMLInputElement | null>(null)

const switchLanguage = (target: AppLocale) => {
  if (locale.value !== target) {
    setLocalePreference(target)
  }
}

onMounted(() => {
  passwordInputRef.value?.focus()
})

const clearInlineError = () => {
  if (errorKey.value) errorKey.value = null
}

const resolveErrorKey = (err: unknown): PlainMessageKey => {
  if (isApiClientError(err)) {
    if (err.status === 401 || err.kind === 'unauthorized') {
      return 'login.errorWrongPassword'
    }
    if (err.status === 429) {
      return 'login.errorRateLimited'
    }
    if (err.status === 503) {
      return 'login.errorServiceUnavailable'
    }
    if (err.kind === 'network' || err.kind === 'timeout') {
      return 'login.errorNetwork'
    }
  }
  return 'login.errorGeneric'
}

const handleSubmit = async () => {
  if (submitting.value || !password.value.trim()) return
  submitting.value = true
  errorKey.value = null
  try {
    await loginWithPassword(password.value)
    const dest = consumeSpaLoginReturn(
      typeof route.query.return_to === 'string' ? route.query.return_to : undefined
    )
    await router.replace(dest)
  } catch (err) {
    errorKey.value = resolveErrorKey(err)
    await nextTick()
    passwordInputRef.value?.focus()
    passwordInputRef.value?.select()
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <main class="relative z-[1] flex min-h-dvh w-full items-center justify-center px-4 py-8 text-ink">
    <section
      class="workspace-material relative w-full max-w-[360px] rounded-2xl p-6 sm:p-8"
      aria-labelledby="mochy-login-title"
    >
      <div class="flex flex-col items-start">
        <div class="flex w-full items-start justify-between gap-3">
          <div class="h-12 w-12 overflow-hidden rounded-xl shadow-0">
            <BrandMark :art="siteMark" context="tile" />
          </div>
          <div
            role="group"
            :aria-label="t('login.languageSwitch')"
            data-testid="login-language-switch"
            class="inline-flex items-center gap-1 text-xs"
          >
            <button
              type="button"
              class="login-lang-btn rounded-md px-1.5 py-1 transition-colors"
              :class="locale === 'zh-CN' ? 'font-medium text-ink' : 'text-ink-3 hover:text-ink-2'"
              :aria-pressed="locale === 'zh-CN'"
              @click="switchLanguage('zh-CN')"
            >
              {{ t('login.langZh') }}
            </button>
            <span class="text-ink-3 select-none" aria-hidden="true">/</span>
            <button
              type="button"
              class="login-lang-btn rounded-md px-1.5 py-1 transition-colors"
              :class="locale === 'en' ? 'font-medium text-ink' : 'text-ink-3 hover:text-ink-2'"
              :aria-pressed="locale === 'en'"
              @click="switchLanguage('en')"
            >
              {{ t('login.langEn') }}
            </button>
          </div>
        </div>
        <h1 id="mochy-login-title" class="mt-4 text-base font-medium text-ink">
          {{ t('login.title') }}
        </h1>
        <p class="mt-1 text-sm text-ink-2">{{ t('login.subtitle') }}</p>
      </div>

      <form class="mt-6 flex flex-col gap-4" @submit.prevent="handleSubmit">
        <div class="flex flex-col gap-2">
          <label for="mochy-login-password" class="sr-only">{{ t('login.passwordLabel') }}</label>
          <div class="relative flex items-center">
            <input
              id="mochy-login-password"
              ref="passwordInputRef"
              v-model="password"
              :type="showPassword ? 'text' : 'password'"
              name="password"
              autocomplete="current-password"
              :disabled="submitting"
              :aria-invalid="errorKey ? 'true' : undefined"
              :aria-describedby="errorKey ? 'mochy-login-error' : undefined"
              :placeholder="t('login.passwordPlaceholder')"
              class="login-input surface-input h-10 w-full rounded-md pl-3 pr-11 text-sm text-ink placeholder:text-ink-3"
              @input="clearInlineError"
            />
            <button
              type="button"
              class="login-reveal-btn absolute right-0 inline-flex h-10 w-10 items-center justify-center rounded-md text-ink-3 transition-colors hover:text-ink-2"
              :disabled="submitting"
              :aria-label="showPassword ? t('login.hidePassword') : t('login.showPassword')"
              :aria-pressed="showPassword"
              @click="showPassword = !showPassword"
            >
              <EyeOff v-if="showPassword" :size="16" />
              <Eye v-else :size="16" />
            </button>
          </div>

          <p
            v-if="errorKey"
            id="mochy-login-error"
            role="alert"
            class="flex items-center gap-2 text-xs text-danger-ink"
          >
            <AlertCircle :size="14" class="shrink-0" />
            <span>{{ t(errorKey) }}</span>
          </p>
        </div>

        <button
          type="submit"
          class="ms-btn ms-btn-primary ms-btn-lg w-full"
          :disabled="submitting || !password.trim()"
        >
          <Loader2 v-if="submitting" :size="16" class="animate-spin" />
          <span>{{ submitting ? t('login.submitting') : t('login.submit') }}</span>
        </button>
      </form>
    </section>
  </main>
</template>

<style scoped>
.login-input[aria-invalid='true'] {
  box-shadow: inset 0 0 0 1px var(--danger);
}

.login-input[aria-invalid='true']:focus-visible {
  background-color: var(--field);
  box-shadow:
    inset 0 0 0 1px var(--danger),
    0 0 0 3px var(--danger-soft);
}

.login-input:disabled,
.login-reveal-btn:disabled {
  opacity: 0.55;
  cursor: not-allowed;
}

.login-reveal-btn:focus-visible,
.login-lang-btn:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: -2px;
}
</style>
