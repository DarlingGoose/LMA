interface ActivePlayback {
  owner: symbol
  stop: () => void
}

let active: ActivePlayback | undefined

export function claimWidgetPlayback(
  owner: symbol,
  stop: () => void,
): void {
  const previous = active

  active = { owner, stop }

  if (previous && previous.owner !== owner) {
    previous.stop()
  }
}

export function releaseWidgetPlayback(
  owner: symbol,
): void {
  if (active?.owner === owner) {
    active = undefined
  }
}
