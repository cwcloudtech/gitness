import { useState } from "react";
import { FiMonitor } from "react-icons/fi";
import { LANGUAGES, lang, t, tn } from "../i18n";
import { api } from "../lib/api";
import { usePage } from "../lib/page";
import { setLang, setTheme, themeChoice } from "../lib/preferences";
import { session, setUser, useUser } from "../lib/session";
import { useApi } from "../lib/useApi";
import { Alert, Badge, Card, Empty, Loaded, PageHead, Time } from "../ui/bits";
import { Action, Button, CopyField } from "../ui/controls";
import { Field, Form } from "../ui/form";
import { toast } from "../ui/toast";
import { Tokens } from "../ui/tokens";

const useTitle = (title) => usePage([title, t("User settings")], { crumbs: [[t("User settings"), "/-/user_settings/profile"], [title]] });

export function Profile() {
  useTitle(t("Profile"));
  const user = useUser();
  return (
    <>
      <PageHead title={t("Profile")} sub={`@${user.username} · ${user.email}`} />
      <Card>
        <Form submit={t("Update profile settings")} onSubmit={async (form) => { const next = await api.put("/v1/user", form); session.set((s) => ({ ...s, user: next })); toast.ok(t("Saved")); }}
          values={Object.fromEntries(["name", "public_email", "job_title", "location", "website_url", "bio"].map((k) => [k, user[k] || ""]))}
          fields={[
            { name: "name", label: t("Full name"), required: true, autoComplete: "name" },
            { name: "public_email", label: t("Public email"), type: "email", hint: t("Shown on your profile. Leave it blank to hide it.") },
            { name: "job_title", label: t("Job title") },
            { name: "location", label: t("Location") },
            { name: "website_url", label: t("Website"), type: "url", placeholder: "https://" },
            { name: "bio", label: t("Bio"), type: "textarea", rows: 3, maxLength: 250 },
          ]} />
        <p className="muted">{t("Your picture is the one of your email on Gravatar.")}</p>
      </Card>
    </>
  );
}

export function Password() {
  useTitle(t("Password"));
  return (
    <>
      <PageHead title={t("Password")} sub={t("Changing it closes your other sessions.")} />
      <Card>
        <Form submit={t("Save password")}
          onSubmit={async ({ again, ...form }, reset) => {
            if (again !== form.password) throw new Error(t("The two passwords are different."));
            await api.put("/v1/user/password", form);
            toast.ok(t("Your password is changed"));
            reset();
          }}
          fields={[
            { name: "current_password", label: t("Current password"), type: "password", required: true, autoComplete: "current-password" },
            { name: "password", label: t("New password"), type: "password", required: true, minLength: 8, autoComplete: "new-password", hint: t("At least 8 characters.") },
            { name: "again", label: t("Password confirmation"), type: "password", required: true, autoComplete: "new-password" },
          ]} />
      </Card>
    </>
  );
}

export function AccessTokens() {
  useTitle(t("Access tokens"));
  const user = useUser();
  return <><PageHead title={t("Personal access tokens")} sub={t("They sign your scripts and your git clients in, instead of your password.")} /><Tokens path="/personal_access_tokens" createPath="/user/personal_access_tokens" params={{ user_id: user.id }} /></>;
}

export function SshKeys() {
  useTitle(t("SSH keys"));
  const list = useApi("/user/keys", { per_page: 100 });
  return (
    <>
      <PageHead title={t("SSH keys")} sub={t("They let your computer push and pull over SSH.")} />
      <Card title={t("Add an SSH key")}>
        <Form key={list.data?.length} submit={t("Add key")} onSubmit={async (form) => { await api.post("/user/keys", form); list.reload(); }}
          fields={(form, set) => [
            { name: "key", label: t("Key"), type: "textarea", required: true, className: "mono", placeholder: "ssh-ed25519 …", hint: t("The public one: the file which ends with .pub."), onChange: (v) => !form.title && set("title", v.trim().split(/\s+/)[2] || "") },
            { name: "title", label: t("Title"), required: true },
            { name: "expires_at", label: t("Expiration date (optional)"), type: "date" },
          ]} />
      </Card>
      <Card title={t("Your SSH keys")} count={list.data?.length} flush>
        <Loaded from={list} lines={2} empty={<Empty title={t("No SSH key yet")} />}>
          {(keys) => <ul className="rows">{keys.map((k) => <li className="row" key={k.id}><div className="grow"><strong>{k.title}</strong><p className="muted mono ellipsis">{k.key}</p></div><span className="muted">{k.last_used_at ? <>{t("Last used")} <Time at={k.last_used_at} /></> : t("Never used")}</span><Action small confirm={t("This key can't be used anymore.")} run={async () => { await api.del(`/user/keys/${k.id}`); list.reload(); }}>{t("Remove")}</Action></li>)}</ul>}
        </Loaded>
      </Card>
    </>
  );
}

const browser = (agent = "") => {
  const name = /(Edg|OPR|Firefox|Chrome|Safari|curl)[\w]*\/[\d]+/.exec(agent)?.[1];
  const system = /Windows|Android|iPhone|iPad|Mac OS X|Linux/.exec(agent)?.[0];
  return [{ Edg: "Edge", OPR: "Opera" }[name] || name || agent.slice(0, 40) || "?", system].filter(Boolean).join(" · ");
};

export function Sessions() {
  useTitle(t("Active sessions"));
  const list = useApi("/v1/sessions");
  return (
    <>
      <PageHead title={t("Active sessions")} sub={t("The devices where your account is signed in. Close the ones you don't know.")} />
      <Loaded from={list}>
        {(rows) => <ul className="rows">{rows.map((s) => <li className="row" key={s.id}><FiMonitor aria-hidden /><div className="grow"><div className="row-title"><strong>{browser(s.user_agent)}</strong>{s.current && <Badge kind="success">{t("This session")}</Badge>}</div><div className="row-sub muted"><span>{s.ip}</span><span>{t("signed in")} <Time at={s.created_at} /></span><span>{t("last seen")} <Time at={s.last_seen_at} /></span></div></div>{!s.current && <Action small confirm={t("This device is signed out.")} run={async () => { await api.del(`/v1/sessions/${s.id}`); list.reload(); }}>{t("Close")}</Action>}</li>)}</ul>}
      </Loaded>
    </>
  );
}

export function Preferences() {
  useTitle(t("Preferences"));
  const [choice, setChoice] = useState(themeChoice());
  return (
    <>
      <PageHead title={t("Preferences")} />
      <Card>
        <Field type="radio" label={t("Appearance")} value={choice} onChange={(v) => { setTheme(v); setChoice(v); }} options={[["light", t("Light")], ["dark", t("Dark")], ["auto", t("Auto"), t("The one of your system.")]]} />
        <Field type="select" label={t("Language")} value={lang} onChange={async (v) => { api.put("/v1/user", { preferred_language: { zh: "zh_CN" }[v] || v }).catch(() => {}); await setLang(v); }} options={Object.entries(LANGUAGES)} />
      </Card>
    </>
  );
}

export function Account() {
  useTitle(t("Two-factor authentication"));
  const list = useApi("/v1/mfa");
  const [enrolling, setEnrolling] = useState(null);
  const [codes, setCodes] = useState(null);
  const methods = list.data || [];
  const refresh = async () => {
    list.reload();
    setUser(await api.get("/user"));
  };
  const start = async (form) => setEnrolling(await api.post("/v1/mfa", form));
  return (
    <>
      <PageHead title={t("Two-factor authentication")} sub={t("After your password, a code from your phone: a stolen password isn't enough anymore.")} />
      {codes && <Alert kind="success"><p>{t("Keep these recovery codes: each one signs you in once, without your phone.")}</p><pre className="commands">{codes.join("\n")}</pre></Alert>}
      <Loaded from={list} lines={3}>
        {() => (
          <Card title={t("Authenticators")} flush>
            {methods.length ? <ul className="rows">{methods.map((m) => <li className="row" key={m.id}><div className="grow"><strong>{m.name || t("Authenticator app")}</strong> {m.confirmed === false && <Badge kind="warning">{t("Not confirmed")}</Badge>}<p className="muted"><Time at={m.created_at} />{m.confirmed && ` · ${tn(m.recovery_codes_left, "{n} recovery code left", "{n} recovery codes left")}`}</p></div><Action small confirm={t("Your password alone signs you in when no authenticator is left.")} run={async () => { await api.del(`/v1/mfa/${m.id}`); await refresh(); }}>{t("Remove")}</Action></li>)}</ul> : <p className="muted pad">{t("Two-factor authentication is off.")}</p>}
          </Card>
        )}
      </Loaded>
      {!enrolling ? (
        !list.error && <Card title={t("Add an authenticator app")}><Form submit={t("Continue")} onSubmit={start} values={{ name: t("My phone") }} fields={[{ name: "name", label: t("Name"), required: true }]} /></Card>
      ) : (
        <Card title={t("Scan this code with your app")}>
          <div className="enroll">
            <img src={enrolling.qr_code} width="200" height="200" alt={t("QR code")} />
            <div>
              <CopyField label={t("Or type this key in it")} value={enrolling.secret} />
              <Form submit={t("Turn on")} onCancel={() => setEnrolling(null)} fields={[{ name: "code", label: t("Code shown by the app"), required: true, autoFocus: true, inputMode: "numeric", autoComplete: "one-time-code" }]}
                onSubmit={async ({ code }) => { const res = await api.post(`/v1/mfa/${enrolling.id}/confirm`, { code: code.replace(/\s/g, "") }); setEnrolling(null); setCodes(res.recovery_codes); toast.ok(t("Two-factor authentication is on")); await refresh(); }} />
            </div>
          </div>
        </Card>
      )}
      <p><Button to="/-/user_settings/active_sessions">{t("Active sessions")}</Button></p>
    </>
  );
}
