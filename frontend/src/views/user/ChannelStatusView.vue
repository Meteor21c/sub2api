<template>
  <AppLayout>
    <ChannelStatusV2View v-if="details" />
    <template v-else>
      <nav class="monitor-nav" :aria-label="t('nav.channelStatus')">
        <RouterLink
          v-for="item in sections" :key="item.id" v-slot="{ href, navigate }"
          :to="item.to" custom
        >
          <a
            :href="href" :aria-current="section === item.id ? 'page' : undefined"
            class="monitor-link" @click="navigate"
          >
            <Icon :name="item.icon" size="sm" class="hidden sm:block" />
            {{ item.label }}
          </a>
        </RouterLink>
      </nav>

      <ModelTestsView v-if="section !== 'status'" :key="'tests-' + auth.user?.id" embedded />
      <ChannelStatusV1View v-else-if="isV1" />
      <ChannelStatusCardsView v-else :key="auth.user?.id" />
    </template>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, defineAsyncComponent } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute } from 'vue-router'
import AppLayout from '@/components/layout/AppLayout.vue'
import Icon from '@/components/icons/Icon.vue'
import { useAuthStore } from '@/stores/auth'
import { isChannelMonitorV1Mode } from '@/utils/featureFlags'
import { cardRange } from '@/features/channel-monitor-v2/monitorCards'
import ChannelStatusCardsView from './ChannelStatusCardsView.vue'

// Only the selected page fetches data. Switching views does not cancel
// submitted tests, which are owned by the server.
const ModelTestsView = defineAsyncComponent(() => import('./ModelTestsView.vue'))
const ChannelStatusV1View = defineAsyncComponent(() => import('./ChannelStatusV1View.vue'))
const ChannelStatusV2View = defineAsyncComponent(() => import('./ChannelStatusV2View.vue'))
const auth = useAuthStore()
const route = useRoute()
const { t } = useI18n()
const isV1 = computed(() => isChannelMonitorV1Mode())
const details = computed(() => !isV1.value && auth.isAdmin && route.query.view === 'details')
const section = computed(() => route.query.view === 'tests'
  ? (route.query.tab === 'mine' ? 'mine' : 'automatic')
  : 'status')
const sections = computed(() => {
  const range = route.query.range ? cardRange(route.query.range) : undefined
  return [
    { id: 'status', label: t('channelMonitorV2.cards.overview'), icon: 'chart', to: { path: '/monitor', query: { range } } },
    { id: 'automatic', label: t('modelTests.title'), icon: 'beaker', to: { path: '/monitor', query: { range, view: 'tests' } } },
    { id: 'mine', label: t('modelTests.mine'), icon: 'user', to: { path: '/monitor', query: { range, view: 'tests', tab: 'mine' } } },
  ] as const
})
</script>

<style scoped>
.monitor-nav { @apply mb-5 flex items-center gap-1 border-b border-gray-200/90 dark:border-dark-700 sm:gap-4; }
.monitor-link {
  @apply -mb-px flex min-h-11 flex-1 items-center justify-center gap-2 border-b-2 border-transparent px-1 pb-2 pt-1 text-center text-[13px] font-medium text-gray-500 transition-colors hover:text-primary-700 focus-visible:outline-primary-500 dark:text-dark-300 dark:hover:text-primary-300 sm:flex-none sm:px-3 sm:text-sm;
}
.monitor-link[aria-current="page"] { @apply border-primary-500 font-semibold text-primary-700 dark:border-primary-400 dark:text-primary-300; }
</style>
