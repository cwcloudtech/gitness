import { useEffect, useState } from "react";
import type { ReactNode } from "react";
import type { IconType } from "react-icons";
import { FaGithub, FaGoogle } from "react-icons/fa";
import { FiCompass, FiGlobe, FiKey } from "react-icons/fi";
import { Link, Navigate, useLocation, useSearchParams } from "react-router-dom";
import { LANGUAGES, lang, t } from "../i18n";
import type { Lang } from "../i18n";
import { api, enc } from "../lib/api";
import type { Problem } from "../lib/api";
import { brandOf } from "../lib/instance";
import { usePage } from "../lib/page";
import { setLang } from "../lib/preferences";
import { session, setUser, signOut } from "../lib/session";
import type { Config, Confirmation as Confirmed, SessionState, User } from "../types";
import { Alert, Skeleton } from "../ui/bits";
import { Form } from "../ui/form";
import { Button, Select } from "../ui/controls";
import { useErrorToast } from "../ui/toast";

const icons: Record<string, IconType> = { google: FaGoogle, github: FaGithub };

/** Once signed in. The API sends the user back to a SAML application itself: this isn't a page. */
function Go({ to }: { to: string }) {
  const outside = to.startsWith("/v1/");
  useEffect(() => { if (outside) window.location.replace(to); }, [outside, to]);
  return outside ? <Shell title={t("Sign in")}><Skeleton lines={2} /></Shell> : <Navigate to={to} replace />;
}

/** Where to go once signed in: only a page of this site. */
const useNext = () => {
  const { state } = useLocation();
  const [query] = useSearchParams();
  const next = state?.from || query.get("back") || query.get("redirect_to") || "/";
  return /^\/(?![/\\])/.test(next) && !/^\/(users\/sign_|login)/.test(next) ? next : "/";
};

export const Shell = ({ title, children }: { title: string; children?: ReactNode }) => {
  const { large, name } = brandOf(session.use().config);
  return (
  <main className="auth">
    <div className="auth-box">
      <img src={large} alt={name} />
      <h1>{title}</h1>
      {children}
      <footer className="auth-foot">
        <Button to="/explore" icon={FiCompass}>{t("Explore")}</Button>
        <Select aria-label={t("Language")} icon={FiGlobe} heading={t("Language")} value={lang} onChange={setLang} options={Object.entries(LANGUAGES) as [Lang, string][]} />
      </footer>
    </div>
  </main>
  );
};

const Providers = ({ list, saml, next }: { list: Config["oidc"]; saml: Config["saml"]; next: string }) =>
  (list?.length > 0 || saml) && (
    <div className="providers">
      <p className="or"><span>{t("or sign in with")}</span></p>
      {list.map(({ id, name }) => {
        const Icon = icons[id] || FiKey;
        return <a key={id} className="btn btn-default" href={`/v1/oidc/${encodeURIComponent(id)}/login?back=${encodeURIComponent(next)}`}><Icon aria-hidden /><span>{name || id}</span></a>;
      })}
      {saml && <a className="btn btn-default" href={`/v1/saml/login?back=${enc(next)}`}><FiKey aria-hidden /><span>{saml.name}</span></a>}
    </div>
  );

/** The codes which the API adds to the address after a sign-in with a provider. */
const refusals = (): Record<string, string> => ({
  oidc_unverified_email: t("The provider didn't verify your email."),
  oidc_wrong_group: t("Your account isn't in an allowed group."),
  oidc_no_account: t("No account has this email: ask an administrator to create it."),
  oidc_unconfirmed_account: t("The account with this email isn't confirmed."),
  oidc_other_identity: t("This account is already linked to another identity."),
  oidc_blocked: t("This account is blocked."),
  oidc_unknown_provider: t("This sign-in provider isn't configured."),
  saml_not_linked: t("An account has this email, but isn't linked to this provider: sign in with your password, then link it in your account settings."),
});

/** A page which only says something. */
const Notice = ({ title, children }: { title: string; children: ReactNode }) => <Shell title={title}><Alert kind="success">{children}</Alert><p><Link to="/users/sign_in">{t("Sign in")}</Link></p></Shell>;

const Ask = ({ title, path, submit }: { title: string; path: string; submit: string }) => {
  usePage(title);
  const [sent, setSent] = useState(false);
  if (sent) return <Notice title={title}>{t("If an account has this address, an e-mail is on its way.")}</Notice>;
  return (
    <Shell title={title}>
      <Form quiet submit={submit} onSubmit={async (form) => { await api.post(path, form); setSent(true); }} fields={[{ name: "email", label: t("Email"), type: "email", required: true, autoComplete: "email", autoFocus: true }]} />
      <p><Link to="/users/sign_in">{t("Sign in")}</Link></p>
    </Shell>
  );
};

export const ForgottenPassword = () => <Ask title={t("Forgot your password?")} path="/v1/password/forgot" submit={t("Send the link")} />;
export const NewConfirmation = () => <Ask title={t("Confirm your address")} path="/v1/confirmation/resend" submit={t("Send the link")} />;

/** The token of a link, taken out of the address so that it isn't kept in the history. */
const useToken = (name: string) => {
  const [token] = useState(() => new URLSearchParams(window.location.search).get(name) || "");
  useEffect(() => window.history.replaceState(window.history.state, "", window.location.pathname), []);
  return token;
};

export function NewPassword() {
  const title = t("Choose a new password");
  usePage(title);
  const token = useToken("reset_password_token");
  const [done, setDone] = useState(false);
  if (done) return <Notice title={title}>{t("Your password is changed")}</Notice>;
  return (
    <Shell title={title}>
      <Form<{ password: string; again: string }> quiet submit={t("Save password")}
        onSubmit={async ({ password, again }) => {
          if (again !== password) throw new Error(t("The two passwords are different."));
          await api.post("/v1/password/reset", { token, password }).catch((e: Problem) => { throw e.data?.code === "invalid_link" ? new Error(t("This link is invalid, already used or too old: ask for another one.")) : e; });
          setDone(true);
        }}
        fields={[
          { name: "password", label: t("New password"), type: "password", required: true, minLength: 8, autoComplete: "new-password", autoFocus: true, hint: t("At least 8 characters.") },
          { name: "again", label: t("Password confirmation"), type: "password", required: true, autoComplete: "new-password" },
        ]} />
      <p><Link to="/users/password/new">{t("Ask for another link")}</Link></p>
    </Shell>
  );
}

/** A click is asked for: the mail servers which open the links would use it up. */
export function Confirmation() {
  const title = t("Confirm your address");
  usePage(title);
  const token = useToken("confirmation_token");
  const [done, setDone] = useState("");
  if (done) return <Notice title={title}>{t("{address} is confirmed.", { address: done })}</Notice>;
  return (
    <Shell title={title}>
      <Form quiet submit={t("Confirm my address")} fields={[]}
        onSubmit={async () => {
          const res = await api.post<Confirmed>("/v1/confirmation", { token }).catch((e: Problem) => { throw e.data?.code === "invalid_link" ? new Error(t("This link is invalid, already used or too old: ask for another one.")) : e; });
          const { user } = session.get();
          if (user) setUser(await api.get<User>("/user").catch(() => user));
          setDone(res.email);
        }} />
      <p><Link to="/users/confirmation/new">{t("Ask for another link")}</Link></p>
    </Shell>
  );
}

export function SignIn() {
  usePage(t("Sign in"), { index: true, description: t("Sign in to gitness: Git repositories, issues, merge requests and CI/CD.") });
  const { user, config, pending } = session.use();
  const next = useNext();
  const [query] = useSearchParams();
  const { state } = useLocation();
  const [mfa, setMfa] = useState(!!pending || query.get("mfa_required") === "true");
  const [unconfirmed, setUnconfirmed] = useState(false);
  const refused = refusals()[query.get("error")!] || (query.get("error") && t("The provider refused the sign-in."));
  useErrorToast(refused ? { message: refused, cid: query.get("cid")?.slice(0, 40) } : null);
  // An application may want the user to sign in again.
  const [leaving, setLeaving] = useState(query.get("again") === "true" && !!user);
  useEffect(() => {
    if (leaving) signOut().catch(() => {}).finally(() => setLeaving(false));
  }, [leaving]);
  if (leaving) return <Shell title={t("Sign in")}><Skeleton lines={2} /></Shell>;
  if (user) return <Go to={next} />;

  const signIn = async ({ login, password }: { login: string; password: string }) => {
    const res = await api.post<SessionState>("/v1/session", { login, password }).catch((e: Problem) => { if (e.data?.code === "unconfirmed") setUnconfirmed(true); throw e; });
    if (res.mfa_required) setMfa(true);
    else setUser(res.user!);
  };
  const check = async ({ code }: { code: string }) => {
    const res = await api.post<SessionState>("/v1/session/mfa", { code: code.replace(/\s/g, "") });
    setUser(res?.user || (await api.get<User>("/user")));
  };
  if (mfa)
    return (
      <Shell title={t("Two-factor authentication")}>
        <Form quiet key="mfa" submit={t("Verify")} onSubmit={check} onCancel={() => setMfa(false)}
          fields={[{ name: "code", label: t("Code"), required: true, inputMode: "numeric", autoComplete: "one-time-code", autoFocus: true, hint: t("The code of your authenticator app, or a recovery code.") }]} />
      </Shell>
    );
  return (
    <Shell title={t("Sign in to {name}", { name: brandOf(config).name })}>
      <Form quiet submit={t("Sign in")} onSubmit={signIn}
        fields={[
          { name: "login", label: t("Username or email"), required: true, autoComplete: "username", autoFocus: true, autoCapitalize: "none" },
          { name: "password", label: t("Password"), type: "password", required: true, autoComplete: "current-password" },
        ]} />
      {unconfirmed && config.mail_enabled && <p><Link to="/users/confirmation/new">{t("Send the confirmation link again")}</Link></p>}
      {config.password_reset && <p><Link to="/users/password/new">{t("Forgot your password?")}</Link></p>}
      <Providers list={config.oidc} saml={config.saml} next={next} />
      {config.signup_enabled && <p>{t("No account yet?")} <Link to="/users/sign_up" state={state}>{t("Register now")}</Link></p>}
    </Shell>
  );
}

export function SignUp() {
  usePage(t("Register"), { index: true });
  const { user, config } = session.use();
  const next = useNext();
  const { state } = useLocation();
  const [waiting, setWaiting] = useState("");
  if (waiting) return <Notice title={t("Register")}>{waiting === "confirmation_sent" ? t("Open the link sent to your address, then sign in.") : t("Your account waits for the approval of an administrator.")}</Notice>;
  if (user) return <Go to={next} />;
  if (!config.signup_enabled) return <Navigate to="/users/sign_in" replace />;
  return (
    <Shell title={t("Register")}>
      <Form quiet submit={t("Register")} onSubmit={async (form) => { const res = await api.post<{ user?: User; code: string }>("/v1/signup", form); if (res.user) setUser(res.user); else setWaiting(res.code); }}
        fields={[
          { name: "name", label: t("Full name"), required: true, autoComplete: "name" },
          { name: "username", label: t("Username"), required: true, autoComplete: "username", pattern: "[a-zA-Z0-9_][a-zA-Z0-9_.\\-]*", autoCapitalize: "none" },
          { name: "email", label: t("Email"), type: "email", required: true, autoComplete: "email" },
          { name: "password", label: t("Password"), type: "password", required: true, minLength: 8, autoComplete: "new-password", hint: t("At least 8 characters.") },
        ]} />
      <Providers list={config.oidc} saml={config.saml} next={next} />
      <p>{t("Already have an account?")} <Link to="/users/sign_in" state={state}>{t("Sign in")}</Link></p>
    </Shell>
  );
}
