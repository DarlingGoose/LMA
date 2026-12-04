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

  if (!user.value && !isLoginPage && !isPublicPage) {
    await navigateTo({
      path: '/login',
      query: route.fullPath !== '/' ? { redirect: route.fullPath } : undefined,
    })
  } else if (user.value && isLoginPage) {
    await navigateTo('/')
  }
})
