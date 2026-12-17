export type WidgetPlaybackProvider = 'file' | 'hls'

export interface WidgetPlaybackSession {
  id: string
  provider: WidgetPlaybackProvider
  url: string
  expiresAt: number
  idleTimeoutSeconds: number
  close: () => Promise<void>
}

export type WidgetPlaybackLoader = (
  resourceId: string,
  itemId?: string,
  signal?: AbortSignal,
) => Promise<WidgetPlaybackSession>

export interface WidgetPlaybackRequest {
  revision: number
  parameters: Record<string, unknown>
  state: Record<string, unknown>
  event?: string
}

export class WidgetPlaybackError extends Error {
  constructor(
    message: string,
    public readonly status: number,
  ) {
    super(message)
    this.name = 'WidgetPlaybackError'
  }
}

function playbackError(status: number): WidgetPlaybackError {
  const messages: Record<number, string> = {
    400: 'Invalid playback request.',
    401: 'Sign in to play this video.',
    403: 'You no longer have access to this video.',
    404: 'This video is unavailable.',
    409: 'The widget has changed. Refresh and try again.',
    429: 'Too many playback sessions. Close another video.',
    502: 'The media server is unavailable.',
    503: 'Playback is temporarily unavailable.',
  }

  return new WidgetPlaybackError(
    messages[status] || 'Unable to open video.',
    status,
  )
}

export async function createWidgetPlayback(
  endpoint: string,
  request: WidgetPlaybackRequest,
  expectedProvider: WidgetPlaybackProvider,
  signal?: AbortSignal,
): Promise<WidgetPlaybackSession> {
  signal?.throwIfAborted()

  const base = new URL(endpoint, window.location.origin)

  const response = await fetch(base.href, {
    method: 'POST',
    credentials: 'include',
    cache: 'no-store',
    redirect: 'error',
    headers: {
      'Content-Type': 'application/json',
    },
    body: JSON.stringify(request),
    signal,
  })

  if (!response.ok) {
    throw playbackError(response.status)
  }

  const result = await response.json()

  if (
    typeof result.session_id !== 'string' ||
    !/^[a-f0-9]{32}$/.test(result.session_id)
  ) {
    throw new Error('Invalid playback session.')
  }

  const sessionURL = new URL(base.href)
  sessionURL.pathname =
    base.pathname.replace(/\/$/, '') +
    '/' + result.session_id

  sessionURL.search = ''
  sessionURL.hash = ''

  let closing: Promise<void> | undefined

  function close(): Promise<void> {
    if (!closing) {
      closing = fetch(sessionURL.href, {
        method: 'DELETE',
        credentials: 'include',
        cache: 'no-store',
        redirect: 'error',
        keepalive: true,
      }).then(() => undefined).catch(() => undefined)
    }

    return closing
  }

  try {
    if (
      result.provider !== expectedProvider ||
      typeof result.stream_url !== 'string' ||
      !Number.isSafeInteger(result.expires_at) ||
      result.expires_at <= Date.now() / 1000 ||
      !Number.isSafeInteger(result.idle_timeout_seconds) ||
      result.idle_timeout_seconds <= 0
    ) {
      throw new Error('Invalid playback response.')
    }

    const stream = new URL(result.stream_url, base.origin)

    const expected = new URL(sessionURL.href)
    expected.pathname += expectedProvider === 'hls'
      ? '/hls'
      : '/stream'

    if (stream.href !== expected.href) {
      throw new Error('Invalid playback stream URL.')
    }

    signal?.throwIfAborted()

    return {
      id: result.session_id,
      provider: result.provider,
      url: stream.href,
      expiresAt: result.expires_at,
      idleTimeoutSeconds: result.idle_timeout_seconds,
      close,
    }
  } catch (error) {
    void close()
    throw error
  }
}
