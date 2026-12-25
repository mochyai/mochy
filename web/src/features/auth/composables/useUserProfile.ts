import { computed, ref } from 'vue'
import { useAuth } from '@/features/auth/composables/useAuth'
import { getUserAvatarUrl } from '@/shared/api/auth'
import { onAccountReset } from '@/shared/lib/accountReset'

// Shared across callers (settings account card, account detail pane, etc.) so
// bumping after an avatar upload refreshes every consumer together.
const avatarVersion = ref(0)
onAccountReset(() => {
  avatarVersion.value = 0
})

// Derived presentation of the logged-in user (display name, initials, avatar URL).
// Shared by the settings list account card and the account detail pane so the two
// stay in sync. Avatar *upload* logic stays in the detail pane, but bumping the
// version (to bust the cached avatar after an upload) is exposed here so any
// consumer reflects the new image.
export function useUserProfile() {
  const { user } = useAuth()

  const userDisplayName = computed(() => {
    if (!user.value) return 'User'
    return (
      user.value.name || (user.value.preferred_username as string) || user.value.email || 'User'
    )
  })

  const userInitials = computed(() => {
    if (!user.value) return '?'
    const source =
      user.value.name || (user.value.preferred_username as string) || user.value.email || ''
    if (!source) return '?'
    const parts = source.split(/[\s@.]+/).filter(Boolean)
    const first = parts[0] ?? ''
    const second = parts[1] ?? ''
    if (first && second) {
      return ((first[0] ?? '') + (second[0] ?? '')).toUpperCase()
    }
    return first.slice(0, 2).toUpperCase() || '?'
  })

  const avatarUrl = computed(() => {
    if (!user.value?.sub) return null
    const base = getUserAvatarUrl(user.value.sub)
    return avatarVersion.value ? `${base}?v=${avatarVersion.value}` : base
  })

  const bumpAvatarVersion = () => {
    avatarVersion.value = Date.now()
  }

  return { user, userDisplayName, userInitials, avatarUrl, avatarVersion, bumpAvatarVersion }
}
