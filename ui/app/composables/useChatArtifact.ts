export interface ChatArtifact {
  id: string
  kind: 'slides' | 'html' | 'url' | 'markdown'
  title: string
  content: string
}

export function useChatArtifact() {
  const artifact = useState<ChatArtifact | null>('lma-chat-artifact', () => null)
  const panelOpen = useState<boolean>('lma-chat-artifact-open', () => false)

  function openArtifact(next: ChatArtifact) {
    artifact.value = next
    panelOpen.value = true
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
    openArtifact,
    togglePanel,
    closePanel,
    clearArtifact,
  }
}
