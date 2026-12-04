export default defineNuxtRouteMiddleware(async (to) => {
  // Never intercept unmatched routes or backend API paths.
  if (to.matched.length === 0 || to.path.startsWith('/v1/') || to.path === '/user' || to.path.startsWith('/user/')) {
    return
  }

  const { user, fetchUser } = useAuth()
  await fetchUser()

  const isLoginPage = to.path === '/login'
  const isPublicDocPage =
    to.path === '/about'
    || to.path === '/doc'
    || to.path.startsWith('/doc/')
    || to.path === '/docs'
    || to.path.startsWith('/docs/')

  if (!user.value && !isLoginPage && !isPublicDocPage) {
    return navigateTo({
      path: '/login',
      query: to.fullPath !== '/' ? { redirect: to.fullPath } : undefined,
    })
  }
  if (user.value && isLoginPage) {
    return navigateTo('/')
  }
})
