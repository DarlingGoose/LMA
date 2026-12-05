export interface PendingToolApprovalNotice {
  call_id: string
  conversation_id: string
  conversation_title?: string
  server_id: string
  tool_name: string
  created_at: string
}

const STORAGE_ENABLED_KEY = 'lma-browser-notifications-enabled'
const STORAGE_REPLIES_KEY = 'lma-browser-notifications-replies'

let baseTitle = ''

export function useNotifications() {
  const toast = useToast()

  const pendingApprovals = useState<PendingToolApprovalNotice[]>('lma-notif:pending-approvals', () => [])
  const browserEnabled = useState<boolean>('lma-notif:browser-enabled', () => false)
  const notifyReplies = useState<boolean>('lma-notif:notify-replies', () => false)
  const permission = useState<'default' | 'granted' | 'denied' | 'unsupported'>('lma-notif:permission', () => 'default')
  const initialized = useState<boolean>('lma-notif:initialized', () => false)

  function syncTitle() {
    if (!import.meta.client) return
    if (!baseTitle && document.title && !document.title.startsWith('(')) {
      baseTitle = document.title
    }
    const count = pendingApprovals.value.length
    if (count > 0) {
      document.title = `(${count}) Approval needed — ${baseTitle || 'Local Model Anywhere'}`
    } else if (baseTitle) {
      document.title = baseTitle
    }
  }

  function init() {
    if (!import.meta.client || initialized.value) return
    initialized.value = true
    if (!('Notification' in window)) {
      permission.value = 'unsupported'
      browserEnabled.value = false
      return
    }
    permission.value = window.Notification.permission
    try {
      const saved = localStorage.getItem(STORAGE_ENABLED_KEY)
      browserEnabled.value = saved === '1' && window.Notification.permission === 'granted'
      notifyReplies.value = localStorage.getItem(STORAGE_REPLIES_KEY) === '1'
    } catch {
      // ignore storage errors
    }
  }

  async function setBrowserEnabled(next: boolean): Promise<boolean> {
    if (!import.meta.client) return false
    if (!('Notification' in window)) {
      permission.value = 'unsupported'
      toast.add({
        title: 'Browser notifications unsupported',
        description: 'This browser does not support the Notification API.',
        color: 'warning',
      })
      return false
    }
    if (!next) {
      browserEnabled.value = false
      try {
        localStorage.setItem(STORAGE_ENABLED_KEY, '0')
      } catch {
        // ignore
      }
      return false
    }

    let perm = window.Notification.permission
    if (perm === 'default') {
      perm = await window.Notification.requestPermission()
    }
    permission.value = perm
    if (perm !== 'granted') {
      browserEnabled.value = false
      toast.add({
        title: 'Notification permission blocked',
        description: 'Allow notifications for this site in your browser settings to enable desktop alerts.',
        color: 'warning',
      })
      return false
    }

    browserEnabled.value = true
    try {
      localStorage.setItem(STORAGE_ENABLED_KEY, '1')
    } catch {
      // ignore
    }
    return true
  }

  function setNotifyReplies(next: boolean) {
    notifyReplies.value = next
    if (!import.meta.client) return
    try {
      localStorage.setItem(STORAGE_REPLIES_KEY, next ? '1' : '0')
    } catch {
      // ignore
    }
  }

  function sendDesktopNotification(title: string, body: string, opts?: { conversationId?: string; tag?: string; force?: boolean }) {
    if (!import.meta.client) return
    if (!('Notification' in window)) return
    if (!opts?.force && (!browserEnabled.value || window.Notification.permission !== 'granted')) return
    if (!opts?.force && !document.hidden) return

    try {
      const n = new window.Notification(title, {
        body,
        icon: '/favicon.png',
        tag: opts?.tag,
      })
      n.onclick = () => {
        window.focus()
        if (opts?.conversationId) {
          navigateTo({ path: '/', query: { conversation: opts.conversationId } })
        }
        n.close()
      }
    } catch {
      // Ignore browser notification errors.
    }
  }

  function registerPendingApproval(item: PendingToolApprovalNotice, isViewingConversation: boolean) {
    init()
    const exists = pendingApprovals.value.some(p => p.call_id === item.call_id)
    if (!exists) {
      pendingApprovals.value = [item, ...pendingApprovals.value]
    }
    syncTitle()

    const toolLabel = item.server_id ? `${item.server_id}/${item.tool_name}` : item.tool_name
    const chatLabel = item.conversation_title || 'Active chat'

    if (!isViewingConversation) {
      toast.add({
        title: `Approval needed: ${toolLabel}`,
        description: `"${chatLabel}" is waiting for your approval to run this tool.`,
        color: 'warning',
        actions: item.conversation_id
          ? [{
              label: 'Open chat',
              onClick: () => {
                navigateTo({ path: '/', query: { conversation: item.conversation_id } })
              },
            }]
          : undefined,
      })
    }

    if (import.meta.client && document.hidden) {
      sendDesktopNotification(
        `Approval needed: ${toolLabel}`,
        `"${chatLabel}" is waiting for your permission to run ${toolLabel}.`,
        {
          conversationId: item.conversation_id,
          tag: `lma-approval-${item.call_id}`,
        },
      )
    }
  }

  function clearPendingApproval(callId?: string) {
    if (!callId) return
    const next = pendingApprovals.value.filter(p => p.call_id !== callId)
    if (next.length !== pendingApprovals.value.length) {
      pendingApprovals.value = next
      syncTitle()
    }
  }

  function clearConversationApprovals(conversationId?: string) {
    if (!conversationId) return
    const next = pendingApprovals.value.filter(p => p.conversation_id !== conversationId)
    if (next.length !== pendingApprovals.value.length) {
      pendingApprovals.value = next
      syncTitle()
    }
  }

  function notifyReplyFinished(conversationId: string, conversationTitle?: string) {
    init()
    if (!import.meta.client || !document.hidden) return
    if (!browserEnabled.value || !notifyReplies.value) return
    sendDesktopNotification(
      'Reply finished',
      `"${conversationTitle || 'Your chat'}" finished generating a response.`,
      {
        conversationId,
        tag: `lma-reply-${conversationId}`,
      },
    )
  }

  function sendTestNotification() {
    init()
    if (!browserEnabled.value || permission.value !== 'granted') {
      toast.add({
        title: 'Enable browser notifications first',
        color: 'warning',
      })
      return
    }
    sendDesktopNotification(
      'Local Model Anywhere',
      'Browser notifications are enabled. You will be alerted when a chat needs tool approval while you are away.',
      { force: true, tag: 'lma-test-notification' },
    )
  }

  return {
    pendingApprovals,
    browserEnabled,
    notifyReplies,
    permission,
    init,
    setBrowserEnabled,
    setNotifyReplies,
    registerPendingApproval,
    clearPendingApproval,
    clearConversationApprovals,
    notifyReplyFinished,
    sendTestNotification,
  }
}
