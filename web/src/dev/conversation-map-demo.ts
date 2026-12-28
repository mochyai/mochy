import '@/assets/styles/index.css'
import { createApp } from 'vue'
import { createPinia } from 'pinia'
import ConversationMapDemo from '@/dev/ConversationMapDemo.vue'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'

// Dedicated dev entry: no app bootstrap, backend session, or service worker.
const pinia = createPinia()
usePreferenceStore(pinia).initTheme()
createApp(ConversationMapDemo).use(pinia).mount('#app')
