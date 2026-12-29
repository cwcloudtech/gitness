import { lazy, Suspense, useEffect, useState } from "react";
import { t } from "../i18n";
import { api } from "../lib/api";
import { previewCss } from "../lib/instance";
import { usePage } from "../lib/page";
import { loadSession } from "../lib/session";
import { useApi } from "../lib/useApi";
import type { Appearance as Look } from "../types";
import { Card, Loaded, PageHead, Skeleton } from "../ui/bits";
import { Action, Button, PickFile } from "../ui/controls";
import { Field, Form } from "../ui/form";
import { CodePreview, Looks, ThemePreview, accents, codes } from "../ui/looks";
import { attempt } from "../ui/toast";

const CodeEditor = lazy(() => import("../ui/CodeEditor"));

const example = () => `/* ${t("The colors of the buttons and of the menus")} */
:root { --accent: #0f766e; --accent-hover: #0b5f59; --on-accent: #fff; --accent-text: #0b5f59; --nav: #e8f3f2; }
[data-theme="dark"] { --accent-hover: #14918a; --accent-text: #5eead4; --nav: #0b1f1e; }
`;

type Save = (body: Partial<Look> | FormData) => Promise<void>;

function Css({ saved, save }: { saved: string; save: Save }) {
  const [text, setText] = useState(saved);
  const [shown, setShown] = useState(false);
  useEffect(() => {
    previewCss(shown ? text : null);
  }, [shown, text]);
  useEffect(() => () => previewCss(null), []);
  const changed = text.trim() !== saved;
  useEffect(() => {
    if (!changed) return undefined;
    const warn = (e: BeforeUnloadEvent) => e.preventDefault();
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [changed]);
  return (
    <Card title={t("Custom CSS")} sub={t("It comes last: it wins over the default theme and over the ones which the users chose.")}
      actions={<>{!text.trim() && <Button small onClick={() => setText(example())}>{t("Insert an example")}</Button>}<Button small aria-pressed={shown} onClick={() => setShown(!shown)}>{t("Preview")}</Button></>}>
      <Suspense fallback={<Skeleton lines={8} />}><CodeEditor path="custom.css" value={text} onChange={setText} label={t("Custom CSS")} /></Suspense>
      <div className="actions">
        <Action kind="confirm" disabled={!changed} run={async () => { await save({ custom_css: text }); setShown(false); }}>{t("Save changes")}</Action>
        {changed && <Button onClick={() => setText(saved)}>{t("Discard changes")}</Button>}
      </div>
    </Card>
  );
}

interface LogoProps {
  name: "header_logo" | "logo" | "favicon";
  label: string;
  hint: string;
  value: string | null;
  save: Save;
}
function Logo({ name, label, hint, value, save }: LogoProps) {
  const send = (file: File) => {
    const form = new FormData();
    form.append(name, file);
    return attempt(() => save(form), t("Changes successfully saved"));
  };
  return (
    <li className="row">
      <span className="logo-shown">{value ? <img src={value} alt="" /> : "gitness"}</span>
      <div className="grow"><div className="row-title">{label}</div><p className="muted">{hint}</p></div>
      <div className="actions">
        <PickFile accept=".png,.jpg,.jpeg,.gif,.webp,.svg,.ico" label={label} onPick={send} />
        {value && <Action small done={t("Changes successfully saved")} aria-label={t("Remove {name}", { name: label })} run={() => save({ [name]: "" })}>{t("Remove")}</Action>}
      </div>
    </li>
  );
}

/** The look of the instance, for everyone. */
export function Appearance() {
  const title = t("Appearance");
  usePage([title, t("Admin area")], { crumbs: [[t("Admin area"), "/admin"], [title]] });
  const look = useApi<Look>("/v1/appearance");
  const save: Save = async (body) => {
    look.setData(await api.put<Look>("/v1/appearance", body));
    await loadSession(); // every page shows it
  };
  const pick = (name: keyof Look) => (value: string) => attempt(() => save({ [name]: value }), t("Changes successfully saved"));
  return (
    <>
      <PageHead title={title} sub={t("What the visitors and the users see, unless they chose their own theme in their preferences.")} />
      <Loaded from={look}>
        {(x) => (
          <>
            <Card title={t("Default theme")}>
              <div className="form">
                <Field type="radio" label={t("Color mode")} value={x.color_mode || "auto"} onChange={pick("color_mode")} options={[["light", t("Light")], ["dark", t("Dark")], ["auto", t("Auto"), t("The one of their system.")]]} />
                <Looks label={t("Theme")} name="accent" names={accents()} value={x.theme || "default"} onChange={pick("theme")} preview={ThemePreview} />
                <Looks label={t("Syntax highlighting in light mode")} name="code" names={codes()} value={x.code_theme || "white"} onChange={pick("code_theme")} preview={CodePreview} />
                <Looks label={t("Syntax highlighting in dark mode")} name="code-dark" names={codes()} value={x.dark_code_theme || "dark"} onChange={pick("dark_code_theme")} preview={CodePreview} />
              </div>
            </Card>
            <Card title={t("Logos")} sub={t("PNG, JPEG, GIF, WebP, ICO or SVG, 1 MiB at most.")} flush>
              <ul className="rows">
                <Logo name="header_logo" label={t("Top bar")} hint={t("28 pixels high.")} value={x.header_logo} save={save} />
                <Logo name="logo" label={t("Sign-in page")} hint={t("240 pixels wide at most.")} value={x.logo} save={save} />
                <Logo name="favicon" label={t("Icon of the tab")} hint={t("A square picture.")} value={x.favicon} save={save} />
              </ul>
              <div className="pad"><Form key={x.title} values={{ title: x.title }} onSubmit={save} fields={[{ name: "title", label: t("Name beside the logo"), placeholder: "gitness", maxLength: 255 }]} /></div>
            </Card>
            <Card title={t("Search engines")}>
              <Field type="switch" label={t("Ask the search engines not to index this instance")} value={x.noindex} onChange={(noindex) => attempt(() => save({ noindex }), t("Changes successfully saved"))}
                hint={t("Switched off, the public projects and groups can be found on Google and the others, with a sitemap. The private ones never are.")} />
            </Card>
            <Css key={x.custom_css} saved={x.custom_css} save={save} />
          </>
        )}
      </Loaded>
    </>
  );
}
