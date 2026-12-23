<script lang="ts">
  let { color }: { color: string } = $props();
</script>

<span class="project-dot" style:background={color} aria-hidden="true"></span>
