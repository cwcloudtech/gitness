import type { Config, SessionState, User } from "../types";
import { api } from "./api";
import type { Problem } from "./api";
import { showInstance } from "./instance";
import { applyAccount } from "./preferences";
import { store } from "./store";
import { clearCache } from "./useApi";

interface Session {
  user: User | null;
  pending?: boolean;
  banned?: boolean;
  config: Config;
}
/** {user, pending, config, banned}: banned when the address of the visitor is, user is null when signed out, pending when only the second factor is missing. */
export const session = store<Session>({ user: null, config: { signup_enabled: false, oidc: [] } });
export const useUser = () => session.use().user;

export const setUser = (user: User | null) => {
  clearCache();
  applyAccount(user);
  session.set((s) => ({ ...s, user, pending: false }));
};

export async function loadSession() {
  let banned = false;
  const nothing = (e: Problem) => ((banned ||= e.data?.code === "ip_banned"), null);
  const [me, config] = await Promise.all([api.get<SessionState>("/v1/session").catch(nothing), api.get<Config>("/v1/config").catch(nothing)]);
  const styled = showInstance(config?.appearance);
  applyAccount(me?.user);
  await styled;
  session.set({ banned, user: me?.user || null, pending: !!me?.mfa_required, config: { signup_enabled: false, oidc: [], ...config } });
}

export async function signOut() {
  await api.del("/v1/session");
  setUser(null);
}
