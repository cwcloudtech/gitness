import { useState } from "react";
import { FaGithub, FaGoogle } from "react-icons/fa";
import { FiKey } from "react-icons/fi";
import { Link, Navigate, useLocation, useSearchParams } from "react-router-dom";
import { LANGUAGES, lang, t } from "../i18n";
import { api } from "../lib/api";
import { usePage } from "../lib/page";
import { setLang } from "../lib/preferences";
import { session, setUser } from "../lib/session";
import { Alert } from "../ui/bits";
import { Form } from "../ui/form";

const icons = { google: FaGoogle, github: FaGithub };

/** Where to go once signed in: only a page of this site. */
const useNext = () => {
  const { state } = useLocation();
  const [query] = useSearchParams();
  const next = state?.from || query.get("back") || query.get("redirect_to") || "/";
  return /^\/(?![/\\])/.test(next) && !/^\/(users\/sign_|login)/.test(next) ? next : "/";
};

const Shell = ({ title, children }) => (
  <main className="auth">
    <div className="auth-box">
      <img src="/logo.png" alt="gitness" width="240" height="128" />
      <h1>{title}</h1>
      {children}
      <p className="auth-foot muted">
        <Link to="/explore">{t("Explore")}</Link>
        {Object.entries(LANGUAGES).filter(([code]) => code !== lang).map(([code, name]) => <button key={code} type="button" lang={code} className="link" onClick={() => setLang(code)}>{name}</button>)}
      </p>
    </div>
  </main>
);

const Providers = ({ list, next }) =>
  list?.length > 0 && (
    <div className="providers">
      <p className="or"><span>{t("or sign in with")}</span></p>
      {list.map(({ id, name }) => {
        const Icon = icons[id] || FiKey;
        return <a key={id} className="btn btn-default" href={`/v1/oidc/${encodeURIComponent(id)}/login?back=${encodeURIComponent(next)}`}><Icon aria-hidden /><span>{name || id}</span></a>;
      })}
    </div>
  );

/** The codes which the API adds to the address after a sign-in with a provider. */
const refusals = () => ({
  oidc_unverified_email: t("The provider didn't verify your email."),
  oidc_wrong_group: t("Your account isn't in an allowed group."),
  oidc_no_account: t("No account has this email: ask an administrator to create it."),
  oidc_unconfirmed_account: t("The account with this email isn't confirmed."),
  oidc_other_identity: t("This account is already linked to another identity."),
  oidc_blocked: t("This account is blocked."),
  oidc_unknown_provider: t("This sign-in provider isn't configured."),
});

export function SignIn() {
  usePage(t("Sign in"), { index: true, description: t("Sign in to gitness: Git repositories, issues, merge requests and CI/CD.") });
  const { user, config, pending } = session.use();
  const next = useNext();
  const [query] = useSearchParams();
  const { state } = useLocation();
  const [mfa, setMfa] = useState(!!pending || query.get("mfa_required") === "true");
  if (user) return <Navigate to={next} replace />;

  const signIn = async ({ login, password }) => {
    const res = await api.post("/v1/session", { login, password });
    if (res.mfa_required) setMfa(true);
    else setUser(res.user);
  };
  const check = async ({ code }) => {
    const res = await api.post("/v1/session/mfa", { code: code.replace(/\s/g, "") });
    setUser(res?.user || (await api.get("/user")));
  };
  if (mfa)
    return (
      <Shell title={t("Two-factor authentication")}>
        <Form key="mfa" submit={t("Verify")} onSubmit={check} onCancel={() => setMfa(false)}
          fields={[{ name: "code", label: t("Code"), required: true, inputMode: "numeric", autoComplete: "one-time-code", autoFocus: true, hint: t("The code of your authenticator app, or a recovery code.") }]} />
      </Shell>
    );
  const refused = refusals()[query.get("error")] || (query.get("error") && t("The provider refused the sign-in."));
  const cid = query.get("cid");
  return (
    <Shell title={t("Sign in to gitness")}>
      {refused && <Alert kind="danger">{refused}{cid && ` (ref: ${cid.slice(0, 40)})`}</Alert>}
      <Form submit={t("Sign in")} onSubmit={signIn}
        fields={[
          { name: "login", label: t("Username or email"), required: true, autoComplete: "username", autoFocus: true, autoCapitalize: "none" },
          { name: "password", label: t("Password"), type: "password", required: true, autoComplete: "current-password" },
        ]} />
      <Providers list={config.oidc} next={next} />
      {config.signup_enabled && <p>{t("No account yet?")} <Link to="/users/sign_up" state={state}>{t("Register now")}</Link></p>}
    </Shell>
  );
}

export function SignUp() {
  usePage(t("Register"), { index: true });
  const { user, config } = session.use();
  const next = useNext();
  const { state } = useLocation();
  if (user) return <Navigate to={next} replace />;
  if (!config.signup_enabled) return <Navigate to="/users/sign_in" replace />;
  return (
    <Shell title={t("Register")}>
      <Form submit={t("Register")} onSubmit={async (form) => setUser((await api.post("/v1/signup", form)).user)}
        fields={[
          { name: "name", label: t("Full name"), required: true, autoComplete: "name" },
          { name: "username", label: t("Username"), required: true, autoComplete: "username", pattern: "[a-zA-Z0-9_][a-zA-Z0-9_.\\-]*", autoCapitalize: "none" },
          { name: "email", label: t("Email"), type: "email", required: true, autoComplete: "email" },
          { name: "password", label: t("Password"), type: "password", required: true, minLength: 8, autoComplete: "new-password", hint: t("At least 8 characters.") },
        ]} />
      <Providers list={config.oidc} next={next} />
      <p>{t("Already have an account?")} <Link to="/users/sign_in" state={state}>{t("Sign in")}</Link></p>
    </Shell>
  );
}
