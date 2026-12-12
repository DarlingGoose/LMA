import { sanitizePostAuthRedirect } from '~/utils/routing'

export default defineNuxtPlugin(async () => {
  const route = useRoute()
  const { user, authLoaded, fetchUser } = useAuth()

  if (!authLoaded.value) {
    await fetchUser()
  }

  const path = route.path
  const isLoginPage = path === '/login'
  const isPublicPage =
    path === '/about'
    || path === '/doc'
    || path.startsWith('/doc/')
    || path === '/docs'
    || path.startsWith('/docs/')
    || path === '/workspaces/join'

  if (!user.value && path === '/') {
    await navigateTo('/about')
    return
  }

  if (!user.value && !isLoginPage && !isPublicPage) {
    const safeRedirect = sanitizePostAuthRedirect(route.fullPath)
    await navigateTo({
      path: '/login',
      query: safeRedirect ? { redirect: safeRedirect } : undefined,
    })
  } else if (user.value && isLoginPage) {
    const safeRedirect = sanitizePostAuthRedirect(route.query.redirect)
    await navigateTo(safeRedirect || '/overview')
  }
})
