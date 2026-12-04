export default defineNuxtRouteMiddleware(async (to) => {
  const { user, fetchUser } = useAuth()
  await fetchUser()

  const isLoginPage = to.path === '/login'
  if (!user.value && !isLoginPage) {
    return navigateTo({
      path: '/login',
      query: to.fullPath !== '/' ? { redirect: to.fullPath } : undefined,
    })
  }
  if (user.value && isLoginPage) {
    return navigateTo('/')
  }
})
