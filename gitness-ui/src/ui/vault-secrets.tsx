import { useState } from "react";
import { FiChevronRight, FiEye, FiEyeOff, FiFolder, FiGift, FiLock, FiPlus, FiShare2 } from "react-icons/fi";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { t, tn } from "../i18n";
import { api } from "../lib/api";
import { useApi } from "../lib/useApi";
import type { VaultEntry, VaultItem, VaultSecret, VaultWrap } from "../types";
import { Alert, Badge, Card, Loaded, Time } from "./bits";
import { Button, CopyButton, CopyField, Modal } from "./controls";
import type { Option } from "./controls";
import { Form } from "./form";
import type { FormField } from "./form";

interface EntryForm {
  key: string;
  value: string;
  json?: boolean;
}

const base = "/v1/admin/vault";
const to = (path: string) => (path === "/" ? "/admin/vault" : `/admin/vault?${new URLSearchParams({ path })}`);
const lifetimes = (): Option[] => [["900", tn(15, "{n} minute", "{n} minutes")], ["3600", tn(1, "{n} hour", "{n} hours")], ["86400", tn(1, "{n} day", "{n} days")], ["604800", tn(7, "{n} day", "{n} days")], ["2592000", tn(30, "{n} day", "{n} days")]];

interface EntriesProps {
  list: VaultEntry[];
  shown: boolean;
  path?: string;
  onEdit?: (entry: VaultEntry) => void;
  onDelete?: (entry: VaultEntry) => void;
}
/** The entries of a secret, whose values are hidden until they are asked for. */
function Entries({ list, shown, path, onEdit, onDelete }: EntriesProps) {
  // The path for a variable, which can't have another colon.
  const full = (e: VaultEntry) => (path && !path.includes(":") && !e.key.includes(":") ? `${path}:${e.key}` : "");
  return (
    <div className="table-scroll"><table className="table">
      <thead><tr><th>{t("Key")}</th><th>{t("Value")}</th>{onEdit && <th />}</tr></thead>
      <tbody>
        {list.map((e) => (
          <tr key={e.key}>
            <td><span className="mono">{e.key}</span>{full(e) && <CopyButton text={full(e)} title={t("Copy the path for a CI/CD variable")} />}{e.json && <div className="badges"><Badge>JSON</Badge></div>}</td>
            <td className="mono value pre">{shown ? e.value : "•••••"}<CopyButton text={e.value} title={t("Copy value")} /></td>
            {onEdit && <td className="nowrap"><div className="actions"><Button small onClick={() => onEdit(e)}>{t("Edit")}</Button><Button small onClick={() => onDelete?.(e)}>{t("Delete")}</Button>{full(e) && <CopyButton kind={undefined} text={full(e)} title={t("Copy path")} />}</div></td>}
          </tr>
        ))}
      </tbody>
    </table></div>
  );
}

const Reveal = ({ shown, set }: { shown: boolean; set: (shown: boolean) => void }) => <Button small icon={shown ? FiEyeOff : FiEye} onClick={() => set(!shown)}>{shown ? t("Hide values") : t("Reveal values")}</Button>;

const entryFields = (form: Partial<EntryForm>): (FormField | false | undefined)[] => [
  { name: "key", label: t("Key"), required: true, className: "mono", autoComplete: "off", autoCapitalize: "none", maxLength: 255 },
  { name: "value", label: t("Value"), type: "textarea", className: "mono", autoComplete: "off", spellCheck: false },
  form.json && { name: "json", label: t("The value is JSON"), type: "checkbox" },
];

interface ShareForm {
  text: string;
  keys: string[];
  ttl: string;
}
/** Shares entries of a secret, or a text, with a token which reads them once. */
function Share({ secret, url, onClose }: { secret?: VaultSecret; url: string | null; onClose: () => void }) {
  const [made, setMade] = useState<VaultWrap | null>(null);
  const share = async ({ text, keys, ttl }: ShareForm) => setMade(await api.post<VaultWrap>(`${base}/wrap`, { ttl: Number(ttl), ...(secret ? { path: secret.path, keys } : { entries: [{ key: "secret", value: text }] }) }));
  return (
    <Modal title={t("One-time secret")} onClose={onClose} footer={made && <Button onClick={onClose}>{t("Close")}</Button>}>
      {made ? (
        <>
          <Alert kind="warning">{t("Copy this token now: it won't be shown again. The first one who uses it reads the secret, then nobody can.")}</Alert>
          <CopyField label={t("Token")} value={made.token} />
          <CopyField label={t("With the command line of Vault")} value={`VAULT_ADDR=${url} vault unwrap ${made.token}`} />
          <p className="muted">{t("An administrator can also read it here, with the button {name}.", { name: t("Unwrap") })} {t("Expires")} <Time at={made.expires_at} />.</p>
        </>
      ) : (
        <Form submit={t("Wrap")} quiet onCancel={onClose} onSubmit={share} values={{ text: "", keys: secret?.entries.map((e) => e.key), ttl: "86400" }}
          fields={(form) => [
            secret ? { name: "keys", label: t("Entries to share"), type: "check-list", options: secret.entries.map((e): Option => [e.key, e.key]) }
              : { name: "text", label: t("Secret"), type: "textarea", required: true, className: "mono", autoComplete: "off", spellCheck: false },
            { name: "ttl", label: t("Expires after"), type: "select", options: lifetimes() },
            secret && !form.keys.length && { name: "none", render: () => <Alert kind="warning">{t("Choose at least one entry.")}</Alert> },
          ]} />
      )}
    </Modal>
  );
}

function Unwrap({ onClose }: { onClose: () => void }) {
  const [list, setList] = useState<VaultEntry[] | null>(null);
  const [shown, setShown] = useState(false);
  return (
    <Modal title={t("Unwrap a one-time secret")} onClose={onClose} footer={list && <><Reveal shown={shown} set={setShown} /><Button onClick={onClose}>{t("Close")}</Button></>}>
      {list ? (
        <>
          <Alert kind="warning">{t("Keep it now if you need it: this token can't be used again.")}</Alert>
          <Entries list={list} shown={shown} />
        </>
      ) : (
        <Form submit={t("Unwrap")} quiet onCancel={onClose} onSubmit={async ({ token }: { token: string }) => setList(await api.post<VaultEntry[]>(`${base}/unwrap`, { token }))}
          fields={[{ name: "token", label: t("Token"), required: true, className: "mono", autoComplete: "off", autoFocus: true, hint: t("The secret is read once: the token is useless afterwards.") }]} />
      )}
    </Modal>
  );
}

/** The dialog which is open on a secret. */
interface Asked {
  share?: boolean;
  destroy?: boolean;
  /** With the entry, unless it's a new one. */
  edit?: boolean;
  entry?: VaultEntry;
  remove?: VaultEntry;
}
interface Changes {
  entries?: VaultEntry[];
  remove?: string[];
}
function Secret({ path, url }: { path: string; url: string | null }) {
  const go = useNavigate();
  const secret = useApi<VaultSecret>(`${base}/secret`, { path }, { secret: true });
  const [shown, setShown] = useState(false);
  const [asked, setAsked] = useState<Asked | null>(null);
  const close = () => setAsked(null);
  const parent = path.slice(0, path.lastIndexOf("/") + 1);
  const save = async (changes: Changes) => {
    secret.setData(await api.put<VaultSecret>(`${base}/secret`, { path, ...changes }));
    close();
  };
  const destroy = async () => {
    await api.del(`${base}/secret?${new URLSearchParams({ path })}`);
    go(to(parent));
  };
  return (
    <Loaded from={secret} lines={3}>
      {(x) => {
        const last = x.entries.length === 1;
        const entry = asked?.entry;
        return (
          <>
            <div className="toolbar pad">
              {x.versioned && <Badge>{t("Version {n}", { n: x.version! })}</Badge>}
              {x.deleted && <Badge kind="warning">{t("Deleted")}</Badge>}
              {x.updated_at && <span className="muted"><Time at={x.updated_at} /></span>}
              <div className="actions push">
                {!!x.entries.length && <Reveal shown={shown} set={setShown} />}
                {!!x.entries.length && <Button small icon={FiShare2} onClick={() => setAsked({ share: true })}>{t("Wrap")}</Button>}
                <Button small icon={FiPlus} onClick={() => setAsked({ edit: true })}>{t("Add entry")}</Button>
                <Button small onClick={() => setAsked({ destroy: true })}>{t("Delete secret")}</Button>
              </div>
            </div>
            {x.entries.length ? <Entries list={x.entries} shown={shown} path={x.path} onEdit={(e) => setAsked({ edit: true, entry: e })} onDelete={(e) => setAsked(last ? { destroy: true } : { remove: e })} />
              : <p className="muted pad">{x.deleted ? t("The last version is deleted. Adding an entry makes a new one.") : t("There are no entries yet.")}</p>}
            {asked?.edit && (
              <Modal title={entry ? t("Edit entry") : t("Add entry")} onClose={close}>
                <Form submit={entry ? t("Save changes") : t("Add entry")} onCancel={close} values={entry || { key: "", value: "" }} fields={entryFields}
                  onSubmit={({ key, value, json }: EntryForm) => {
                    if (key !== entry?.key && x.entries.some((e) => e.key === key)) throw new Error(t("There is already an entry {name}.", { name: key }));
                    return save({ entries: [{ key, value, json: !!json }], ...(entry && entry.key !== key && { remove: [entry.key] }) });
                  }} />
              </Modal>
            )}
            {asked?.remove && (
              <Modal title={t("Delete entry")} onClose={close}>
                <Form danger submit={t("Delete entry")} onCancel={close} fields={[]} onSubmit={() => save({ remove: [asked.remove!.key] })}><p>{t("The entry {name} is deleted. The jobs which read it will fail.", { name: asked.remove.key })}</p></Form>
              </Modal>
            )}
            {asked?.destroy && (
              <Modal title={t("Delete secret")} onClose={close}>
                <Form danger submit={t("Delete secret")} onCancel={close} fields={[]} onSubmit={destroy}>
                  <Alert kind="danger">
                    <p><strong>{t("This is dangerous, and can't be undone.")}</strong></p>
                    <p>{t("The secret {name} is deleted in Vault, with all its entries and all its versions. The jobs which read it will fail.", { name: path })}</p>
                  </Alert>
                </Form>
              </Modal>
            )}
            {asked?.share && <Share secret={x} url={url} onClose={close} />}
          </>
        );
      }}
    </Loaded>
  );
}

function Folder({ path }: { path: string }) {
  const list = useApi<VaultItem[]>(`${base}/tree`, { path }, { secret: true });
  const [filter, setFilter] = useState("");
  return (
    <Loaded from={list} lines={3} empty={<p className="muted pad">{path === "/" ? t("The token sees no KV engine in this Vault.") : t("This folder is empty.")}</p>}>
      {(all) => {
        const found = all.filter((x) => x.name.toLowerCase().includes(filter.trim().toLowerCase()));
        return (
          <>
            {all.length > 10 && <div className="toolbar pad"><input type="search" value={filter} onChange={(e) => setFilter(e.target.value)} placeholder={t("Filter by name")} aria-label={t("Filter by name")} /></div>}
            <ul className="rows">
              {found.map((x) => (
                <li className="row" key={x.path}>
                  {x.folder ? <FiFolder aria-label={t("Folder")} /> : <FiLock aria-label={t("Secret")} />}
                  <div className="grow"><div className="row-title"><Link className="mono" to={to(x.path)}>{x.name}</Link></div>{x.description && <p className="muted">{x.description}</p>}</div>
                  {x.folder && <FiChevronRight className="muted flip" aria-hidden />}
                </li>
              ))}
            </ul>
            {!found.length && <p className="muted pad">{t("Nothing found")}</p>}
          </>
        );
      }}
    </Loaded>
  );
}

/** Browses the secrets of the Vault. The place is in the address: a folder ends with a slash. */
export function VaultSecrets({ url }: { url: string | null }) {
  const go = useNavigate();
  const [query] = useSearchParams();
  const [asked, setAsked] = useState("");
  const close = () => setAsked("");
  const path = query.get("path") || "/";
  const folder = path.endsWith("/");
  const parts = path.split("/").filter(Boolean);
  const create = async ({ name, key, value }: EntryForm & { name: string }) => {
    const at = path + name.trim().replace(/^\/+|\/+$/g, "");
    await api.put(`${base}/secret`, { path: at, entries: [{ key, value }], create: true });
    close();
    go(to(at));
  };
  return (
    <>
      <Card title={t("Secrets")} flush
        sub={<span className="mono">{parts.length ? <Link to={to("/")}>Vault</Link> : "Vault"}{parts.map((p, i) => <span key={i}> / {i === parts.length - 1 ? p : <Link to={to(`/${parts.slice(0, i + 1).join("/")}/`)}>{p}</Link>}</span>)}</span>}
        actions={<>
          <Button small icon={FiShare2} onClick={() => setAsked("wrap")}>{t("One-time secret")}</Button>
          <Button small icon={FiGift} onClick={() => setAsked("unwrap")}>{t("Unwrap")}</Button>
          {folder && path !== "/" && <Button small kind="confirm" onClick={() => setAsked("create")}>{t("New secret")}</Button>}
        </>}>
        {folder ? <Folder key={path} path={path} /> : <Secret key={path} path={path} url={url} />}
      </Card>
      {asked === "wrap" && <Share url={url} onClose={close} />}
      {asked === "unwrap" && <Unwrap onClose={close} />}
      {asked === "create" && (
        <Modal title={t("New secret")} onClose={close}>
          <Form submit={t("Create secret")} onCancel={close} onSubmit={create} values={{ name: "", key: "", value: "" }}
            fields={[{ name: "name", label: t("Path"), required: true, autoFocus: true, className: "mono", placeholder: "team/shop", autoComplete: "off", autoCapitalize: "none", hint: t("In {name}. A slash makes a folder.", { name: path }) }, ...entryFields({})]} />
        </Modal>
      )}
    </>
  );
}
