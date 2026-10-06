import { computed, ref } from 'vue'
import { defineStore } from 'pinia'

import { signIn as apiSignIn, signOut as apiSignOut, me as apiMe, type User } from '../api/client'

export const useAuthStore = defineStore('auth', () => {
  const user = ref<User | null>(null)
  // `initialised` distinguishes "we have not asked the server yet" from "we
  // asked and nobody is signed in"; the router guard depends on that.
  const initialised = ref(false)

  /**
   * Whether the signed-in account holds a permission.
   *
   * This decides what the panel offers, not what it may do: the server checks
   * every request again. Hiding a page here is about not showing someone a door
   * that will be slammed.
   */
  function can(permission: string): boolean {
    return user.value?.permissions?.includes(permission) ?? false
  }

  const permissions = computed(() => user.value?.permissions ?? [])

  async function refresh(): Promise<void> {
    try {
      user.value = await apiMe()
    } catch {
      // Any failure (401, network, server error) leaves the panel signed out.
      // The login screen surfaces the error if the cause was a real fault.
      user.value = null
    } finally {
      initialised.value = true
    }
  }

  async function signIn(username: string, password: string): Promise<void> {
    user.value = await apiSignIn(username, password)
    initialised.value = true
  }

  async function signOut(): Promise<void> {
    try {
      await apiSignOut()
    } finally {
      user.value = null
    }
  }

  return { user, permissions, initialised, can, refresh, signIn, signOut }
})
