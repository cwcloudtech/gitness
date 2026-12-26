import { useEffect, useRef, useState } from "react";
import { FiCheck } from "react-icons/fi";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { t } from "../i18n";
import { api } from "../lib/api";
import type { Problem } from "../lib/api";
import { brandOf } from "../lib/instance";
import { usePage } from "../lib/page";
import { session, signOut } from "../lib/session";
import type { OAuthDecision } from "../types";
import { appScopes } from "../ui/applications";
import { Alert, Avatar, Skeleton } from "../ui/bits";
import { Button, CopyField } from "../ui/controls";
import { attempt } from "../ui/toast";
import { Shell } from "./auth";

/** /oauth/authorize: another application asks who I am, and maybe more. */
export function Authorize() {
  usePage(t("Authorize an application"));
  const { user, config } = session.use();
  const [query] = useSearchParams();
  const navigate = useNavigate();
  const [ask, setAsk] = useState<OAuthDecision | null>(null);
  const [error, setError] = useState<Problem | null>(null);
  const [busy, setBusy] = useState("");
  const asked = useRef(false);

  const signIn = (again: boolean) => {
    // Once they're back, they've just signed in: it isn't asked twice.
    const back = new URLSearchParams(query);
    const prompt = (back.get("prompt") || "").split(" ").filter((x) => x && x !== "login").join(" ");
    if (prompt) back.set("prompt", prompt);
    else back.delete("prompt");
    back.delete("max_age");
    navigate(`/users/sign_in?${new URLSearchParams({ ...(again && { again: "true" }), back: `/oauth/authorize?${back}` })}`, { replace: true });
  };
  const send = async (decision?: string) => {
    const res = await api.post<OAuthDecision>("/v1/oauth/authorize", { ...Object.fromEntries(query), ...(decision && { decision }) });
    if (res.redirect_to) window.location.replace(res.redirect_to);
    else if (res.sign_in) signIn(!!user);
    else setAsk(res);
  };
  useEffect(() => {
    if (asked.current) return;
    asked.current = true;
    send().catch(setError);
  });
  const decide = async (decision: string) => {
    setBusy(decision);
    if (!(await attempt(async () => { await send(decision); return true; }))) setBusy("");
  };

  if (error) return <Shell title={t("Authorize an application")}><Alert kind="danger">{(error.data?.error_description as string | undefined) || error.message}</Alert><p><Link to="/">{t("Home")}</Link></p></Shell>;
  if (!ask) return <Shell title={t("Authorize an application")}><Skeleton lines={3} /></Shell>;
  if (ask.code) return <Shell title={t("Authorize an application")}><p>{t("Copy this code in the application:")}</p><CopyField value={ask.code} /></Shell>;
  const [app, scopes] = [ask.application!, ask.scopes!];
  const known = appScopes();
  const owner = app.owner && `${app.owner.kind === "user" ? "@" : ""}${app.owner.path}`;
  return (
    <Shell title={t("{application} wants to use your {name} account", { application: app.name, name: brandOf(config).name })}>
      <p className="signed-as"><Avatar of={user} size={24} /> <span>{user?.name} <span className="muted">@{user?.username}</span></span> <Button small kind="ghost" onClick={async () => { await signOut(); signIn(false); }}>{t("Use another account")}</Button></p>
      <ul className="granted">
        {scopes.map((s) => <li key={s}><FiCheck aria-hidden /><span><strong>{s}</strong><br />{known.find(([k]) => k === s)?.[2]}</span></li>)}
      </ul>
      {scopes.some((s) => ["api", "write_repository"].includes(s)) && <Alert kind="warning">{t("It will be able to act in your name. Only accept it if you know it.")}</Alert>}
      <p className="muted">{app.owner ? t("Registered by {name}.", { name: owner! }) : t("Registered by an administrator.")} {ask.returns_to && t("You go back to {address}.", { address: ask.returns_to })}</p>
      <Button kind="confirm" busy={busy === "allow"} disabled={!!busy} onClick={() => decide("allow")}>{t("Authorize")}</Button>
      <Button busy={busy === "deny"} disabled={!!busy} onClick={() => decide("deny")}>{t("Deny")}</Button>
    </Shell>
  );
}
