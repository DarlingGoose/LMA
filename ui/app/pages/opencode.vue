<script setup lang="ts">
// Keep existing bookmarks working while coding lives in the normal chat view.
await navigateTo('/?code=1', { redirectCode: 302, replace: true })
</script>
