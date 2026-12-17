import { readFile } from 'node:fs/promises'
import { resolve } from 'node:path'

const mediaRoot = resolve(import.meta.dirname, 'media', 'hls')

// Vite treats MPEG-TS segment filenames as TypeScript. Serve only the
// synthetic fixture segments as binary before Vite's transform middleware.
export function mediaFixturePlugin() {
  return {
    name: 'media-fixture-segments',
    configureServer(server) {
      server.middlewares.use(async (request, response, next) => {
        const name = /^\/tests\/browser\/media\/hls\/(segment_\d{3}\.ts)$/.exec(
          request.url?.split('?')[0] || '',
        )?.[1]

        if (!name) return next()

        try {
          const segment = await readFile(resolve(mediaRoot, name))
          response.setHeader('Content-Type', 'video/mp2t')
          response.setHeader('Cache-Control', 'no-store')
          response.end(segment)
        } catch (error) {
          next(error)
        }
      })
    },
  }
}
