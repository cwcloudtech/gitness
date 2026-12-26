import { useEffect, useRef, useState } from "react";
import type { CSSProperties, HTMLAttributes, ReactNode } from "react";
import type { IconType } from "react-icons";
import { FiAlertTriangle, FiGlobe, FiLock, FiShield } from "react-icons/fi";
import { Link, useSearchParams } from "react-router-dom";
import { t, tn } from "../i18n";
import { ApiError } from "../lib/api";
import type { PageInfo, Problem } from "../lib/api";
import { dateTime, textOn, timeAgo } from "../lib/format";
import type { Loading } from "../lib/useApi";
import type { Label as LabelData, Someone } from "../types";
import { Button } from "./controls";
import { toast } from "./toast";

export const Time = ({ at }: { at?: string | null }) => (at ? <time dateTime={at} title={dateTime(at)}>{timeAgo(at)}</time> : null);

// The colors of GitLab, picked by the id like it does: a project keeps the one it had.
const tones = ["red", "purple", "purple", "blue", "green", "orange", "neutral"];
const toneOf = (of: Someone | null | undefined, name: string) => tones[(of?.id ?? [...name].reduce((h, c) => (h * 31 + c.charCodeAt(0)) % 9973, 7)) % tones.length];

/** The picture of someone or something, or its first letter. Nothing is behind a picture: it may be transparent. */
export function Avatar({ of, size = 24, square, title }: { of?: Someone | null; size?: number; square?: boolean; title?: string }) {
  const [broken, setBroken] = useState<string | null>(null);
  const name = String(of?.name || of?.username || "?");
  const picture = of?.avatar_url !== broken && of?.avatar_url;
  const cls = `avatar${square ? " avatar-square" : ""}${square && size >= 48 ? " avatar-large" : ""}${picture ? "" : ` avatar-letter tone-${toneOf(of, name)}`}`;
  return (
    <span className={cls} style={{ width: size, height: size, fontSize: size * 0.42 }} title={title} aria-hidden>
      {picture ? <img src={picture} alt="" loading="lazy" referrerPolicy="no-referrer" onError={() => setBroken(picture)} /> : [...name][0].toUpperCase()}
    </span>
  );
}

export const UserLink = ({ user, avatar = true, size = 20 }: { user?: Someone | null; avatar?: boolean; size?: number }) =>
  user ? (
    <Link className="user-link" to={`/${user.username}`} title={`@${user.username}`}>
      {avatar && <Avatar of={user} size={size} />}
      <span>{user.name}</span>
    </Link>
  ) : (
    <span>{t("Ghost User")}</span>
  );

interface BadgeProps extends HTMLAttributes<HTMLSpanElement> {
  kind?: string;
  icon?: IconType | false | null;
}
export const Badge = ({ kind = "neutral", icon: Icon, children, ...rest }: BadgeProps) => <span className={`badge badge-${kind}`} {...rest}>{Icon && <Icon aria-hidden />}{children}</span>;

type LabelLike = Pick<LabelData, "name"> & { [K in "color" | "text_color" | "description"]?: string | null };

/** A label, given as an object or as a name. Scoped labels (key::value) have two parts. */
export function Label({ label, to, onRemove }: { label: string | LabelLike; to?: string; onRemove?: () => void }) {
  const { name, color, text_color, description }: LabelLike = typeof label === "string" ? { name: label } : label;
  const at = name.lastIndexOf("::");
  const style = { "--label": color || "#737278", "--label-text": text_color || textOn(color || "#737278") } as CSSProperties;
  const inside = at > 0 ? <><span>{name.slice(0, at)}</span><span className="scoped">{name.slice(at + 2)}</span></> : <span>{name}</span>;
  return (
    <span className="label" style={style} title={description || undefined}>
      {to ? <Link to={to}>{inside}</Link> : inside}
      {onRemove && <button type="button" onClick={onRemove} aria-label={t("Remove {name}", { name })}>×</button>}
    </span>
  );
}

const visibilities: Record<string, [icon: IconType, name: "Public" | "Internal" | "Private"]> = { public: [FiGlobe, "Public"], internal: [FiShield, "Internal"], private: [FiLock, "Private"] };
export function Visibility({ level }: { level: string }) {
  const [Icon, text] = visibilities[level] || visibilities.private;
  return <span className="muted icon-line" title={t(text)}><Icon aria-label={t(text)} /></span>;
}

export const Empty = ({ title, children, action }: { title: ReactNode; children?: ReactNode; action?: ReactNode }) => (
  <div className="empty">
    <img src="/favicon-96x96.png" alt="" width="72" height="72" />
    <h2>{title}</h2>
    {children && <p>{children}</p>}
    {action}
  </div>
);

export const Skeleton = ({ lines = 6 }: { lines?: number }) => (
  <div className="skeleton" role="status" aria-label={t("Loading")}>
    {Array.from({ length: lines }, (_, i) => <span key={i} style={{ width: `${92 - ((i * 23) % 45)}%` }} />)}
  </div>
);

/** In place of what can't be shown. The answer of the API is told by a toast, again after another try. */
export function Failure({ error, retry }: { error: Problem; retry?: () => void }) {
  const missing = error.status === 404;
  const told = useRef(false);
  const answer = error instanceof ApiError;
  useEffect(() => {
    if (!answer || missing || told.current) return;
    told.current = true;
    toast.error(error);
  }, [error, answer, missing]);
  const again = () => {
    told.current = false;
    if (retry) retry();
    else window.location.reload();
  };
  return (
    <div className="empty" role="alert">
      <FiAlertTriangle size={40} aria-hidden />
      <h2>{missing ? t("Page not found") : error.status === 403 ? t("Access denied") : t("This can't be shown")}</h2>
      {missing ? <p>{t("It doesn't exist, or you don't have the permission to see it.")}</p> : !answer && error.message && <p>{error.message}</p>}
      {(retry || answer) && !missing && error.status !== 403 && <Button onClick={again}>{t("Try again")}</Button>}
    </div>
  );
}

interface LoadedProps<T> {
  from: Pick<Loading<T>, "data" | "error"> & Partial<Loading<T>>;
  lines?: number;
  empty?: ReactNode;
  /** Not needed when there is only an error to show. */
  children?: (data: T) => ReactNode;
}
/** Shows what useApi gives: a skeleton, an error, an empty state or the content. */
export function Loaded<T>({ from, lines, empty, children }: LoadedProps<T>) {
  if (from.error) return <Failure error={from.error} retry={from.reload} />;
  if (from.loading || from.data === undefined) return <Skeleton lines={lines} />;
  if (empty && Array.isArray(from.data) && from.data.length === 0) return empty;
  return children?.(from.data);
}

export function Pager({ page }: { page?: PageInfo | null }) {
  const [query] = useSearchParams();
  if (!page || (!page.next && !page.prev)) return null;
  const to = (n: number) => {
    const q = new URLSearchParams(query);
    q.set("page", String(n));
    return `?${q}`;
  };
  return (
    <nav className="pager" aria-label={t("Pages")}>
      {page.prev ? <Button to={to(page.prev)} small>{t("Previous")}</Button> : <Button small disabled>{t("Previous")}</Button>}
      <span className="muted">{page.pages ? t("Page {n} of {total}", { n: page.page, total: page.pages }) : t("Page {n}", { n: page.page })}</span>
      {page.next ? <Button to={to(page.next)} small>{t("Next")}</Button> : <Button small disabled>{t("Next")}</Button>}
    </nav>
  );
}

export const PageHead = ({ title, children, sub }: { title: ReactNode; children?: ReactNode; sub?: ReactNode }) => (
  <div className="page-head">
    <div><h1>{title}</h1>{sub && <p className="muted">{sub}</p>}</div>
    {children && <div className="actions">{children}</div>}
  </div>
);

interface CardProps {
  title?: ReactNode;
  sub?: ReactNode;
  actions?: ReactNode;
  count?: number | string | null;
  flush?: boolean;
  id?: string;
  children?: ReactNode;
}
/** A titled box, with a list or a form inside. */
export const Card = ({ title, sub, actions, count, children, flush, id }: CardProps) => (
  <section className="card" id={id}>
    {(title || actions) && <header><div><h2>{title}{count != null && <span className="count">{count}</span>}</h2>{sub && <p className="muted">{sub}</p>}</div>{actions && <div className="actions">{actions}</div>}</header>}
    <div className={flush ? "" : "card-body"}>{children}</div>
  </section>
);

export const Alert = ({ kind = "info", children }: { kind?: "info" | "success" | "warning" | "danger"; children?: ReactNode }) => <div className={`alert alert-${kind}`} role={kind === "danger" ? "alert" : undefined}>{children}</div>;

export const Members = ({ list, size = 24 }: { list: Someone[]; size?: number }) => (
  <span className="stack" aria-label={tn(list.length, "{n} person", "{n} people")}>
    {list.slice(0, 4).map((u) => <Link key={u.id} to={`/${u.username}`} title={u.name ?? ""} aria-label={u.name ?? ""}><Avatar of={u} size={size} /></Link>)}
    {list.length > 4 && <span className="muted">+{list.length - 4}</span>}
  </span>
);
