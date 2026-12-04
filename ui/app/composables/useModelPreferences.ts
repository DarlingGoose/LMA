export function useModelPreferences() {
  const api = useApi()
  const preferredConnectorId = useState<string>('lma-pref-connector', () => '')
  const defaultModels = useState<Record<string, string>>('lma-default-models', () => ({}))
  const loaded = useState<boolean>('lma-model-prefs-loaded', () => false)

  async function refreshPreferences() {
    try {
      const res = await api.request<{
        preferred_connector_id?: string
        default_models?: Record<string, string>
      }>('/v1/models/preferences')
      preferredConnectorId.value = res.preferred_connector_id || ''
      defaultModels.value = res.default_models || {}
      loaded.value = true
    } catch {
      // Ignore offline errors.
    }
  }

  async function setPreferredConnector(connectorId: string) {
    await api.request(`/v1/connectors/${encodeURIComponent(connectorId)}/prefer`, { method: 'PUT' })
    preferredConnectorId.value = connectorId
  }

  async function setDefaultModel(connectorId: string, model: string) {
    await api.request(`/v1/connectors/${encodeURIComponent(connectorId)}/default-model`, {
      method: 'PUT',
      body: { model },
    })
    defaultModels.value = {
      ...defaultModels.value,
      [connectorId]: model,
    }
  }

  return {
    preferredConnectorId,
    defaultModels,
    loaded,
    refreshPreferences,
    setPreferredConnector,
    setDefaultModel,
  }
}
