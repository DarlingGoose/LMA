export default defineNuxtRouteMiddleware(async (to) => {
  // Never intercept unmatched routes or backend API paths.
  if (to.matched.length === 0 || to.path.startsWith('/v1/') || to.path === '/user' || to.path.startsWith('/user/')) {
    return
  }

  const { user, authLoaded, fetchUser } = useAuth()
  await fetchUser()

  // On SSR with a separate API origin, the session cookie lives on the API host
  // and is not visible to Nitro SSR. Defer the auth redirect to client hydration.
  if (import.meta.server && !authLoaded.value) {
    return
  }

  const isLoginPage = to.path === '/login'
  const isPublicPage =
    to.path === '/about'
    || to.path === '/doc'
    || to.path.startsWith('/doc/')
    || to.path === '/docs'
    || to.path.startsWith('/docs/')
    || to.path === '/workspaces/join'

  if (!user.value && !isLoginPage && !isPublicPage) {
    return navigateTo({
      path: '/login',
      query: to.fullPath !== '/' ? { redirect: to.fullPath } : undefined,
    })
  }
  if (user.value && isLoginPage) {
    return navigateTo('/')
  }
})
