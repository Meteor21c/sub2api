<template>
  <div v-if="added?.length" class="flex flex-wrap items-baseline gap-1.5 text-sm">
    <span class="mr-1 font-medium text-emerald-700 dark:text-emerald-400">{{ historical ? '上游新增' : '新增' }} {{ added.length }}</span>
    <code v-for="id in added" :key="id" class="break-all rounded-md bg-emerald-50 px-2 py-1 text-xs text-emerald-800 dark:bg-emerald-950/50 dark:text-emerald-300">{{ id }}</code>
  </div>
  <div v-if="removed?.length" class="flex flex-wrap items-baseline gap-1.5 text-sm">
    <span class="mr-1 font-medium text-rose-700 dark:text-rose-400">{{ historical ? '上游移除' : '移除' }} {{ removed.length }}</span>
    <code v-for="id in removed" :key="id" class="break-all rounded-md bg-rose-50 px-2 py-1 text-xs text-rose-800 dark:bg-rose-950/50 dark:text-rose-300">{{ id }}</code>
  </div>
</template>

<script setup lang="ts">
defineProps<{ added?: string[], removed?: string[], historical?: boolean }>()
</script>
