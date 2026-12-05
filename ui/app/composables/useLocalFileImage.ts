export function useLocalFileImage() {
  const api = useApi()
  const { connectors } = useConnectors()

  const activeFileConnector = computed(() =>
    connectors.value.find(c => c.connected && c.healthy && c.capabilities?.files?.enabled)
    ?? connectors.value.find(c => c.connected && c.capabilities?.files?.enabled)
    ?? null,
  )

  function resolveLocalFileImage(relPath: string, connectorId?: string): string | null {
    const cid = connectorId || activeFileConnector.value?.id
    if (!cid || !relPath) return null
    const clean = relPath.replace(/^lma-file:\/\//i, '').replace(/^\/+/, '').trim()
    if (!clean) return null
    return api.resolveUrl(
      `/v1/connectors/${encodeURIComponent(cid)}/files/download?path=${encodeURIComponent(clean)}`,
    )
  }

  return {
    activeFileConnector,
    resolveLocalFileImage,
  }
}
