export interface ChatArtifact {
  id: string
  kind: 'slides' | 'html' | 'url' | 'markdown' | 'code'
  language?: string
  title: string
  content: string
  filePath?: string
  connectorId?: string
  dirty?: boolean
}

export function useChatArtifact() {
  const artifact = useState<ChatArtifact | null>('lma-chat-artifact', () => null)
  const panelOpen = useState<boolean>('lma-chat-artifact-open', () => false)
  const syncWithChat = useState<boolean>('lma-chat-artifact-sync', () => true)

  function openArtifact(next: ChatArtifact) {
    artifact.value = { ...next }
    panelOpen.value = true
  }

  function updateArtifactContent(content: string, markDirty = true) {
    if (!artifact.value) return
    artifact.value = {
      ...artifact.value,
      content,
      dirty: markDirty,
    }
  }

  function setArtifactFile(filePath: string, connectorId?: string, clearDirty = false) {
    if (!artifact.value) return
    artifact.value = {
      ...artifact.value,
      filePath,
      connectorId: connectorId ?? artifact.value.connectorId,
      dirty: clearDirty ? false : artifact.value.dirty,
    }
  }

  function togglePanel() {
    if (!artifact.value) return
    panelOpen.value = !panelOpen.value
  }

  function closePanel() {
    panelOpen.value = false
  }

  function clearArtifact() {
    artifact.value = null
    panelOpen.value = false
  }

  return {
    artifact,
    panelOpen,
    syncWithChat,
    openArtifact,
    updateArtifactContent,
    setArtifactFile,
    togglePanel,
    closePanel,
    clearArtifact,
  }
}
