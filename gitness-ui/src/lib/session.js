import { api } from "./api";
import { applyAccount } from "./preferences";
import { store } from "./store";
import { clearCache } from "./useApi";

/** {user, pending, config}: user is null when signed out, pending when only the second factor is missing. */
export const session = store({ user: null, config: { signup_enabled: false, oidc: [] } });
export const useUser = () => session.use().user;

export const setUser = (user) => {
  clearCache();
  applyAccount(user);
  session.set((s) => ({ ...s, user, pending: false }));
};

export async function loadSession() {
  const [me, config] = await Promise.all([api.get("/v1/session").catch(() => null), api.get("/v1/config").catch(() => null)]);
  applyAccount(me?.user);
  session.set({ user: me?.user || null, pending: !!me?.mfa_required, config: { signup_enabled: false, oidc: [], ...config } });
}

export async function signOut() {
  await api.del("/v1/session");
  setUser(null);
}
