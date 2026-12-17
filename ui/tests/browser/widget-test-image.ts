export function createTestImage() {
  const encoded =
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jP1sAAAAASUVORK5CYII='

  const bytes = Uint8Array.from(
    atob(encoded),
    character => character.charCodeAt(0),
  )

  return {
    url: URL.createObjectURL(
      new Blob([bytes], { type: 'image/png' }),
    ),
    mime: 'image/png',
  }
}
