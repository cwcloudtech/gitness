import type { CSSProperties, ReactNode } from "react";
import { Link } from "react-router-dom";
import { t } from "../i18n";
import type { Pipeline } from "../types";
import { Badge } from "./bits";

// The icons of the statuses of GitLab (@gitlab/svgs, MIT), on a canvas of 22.
const glyphs: Record<string, ReactNode> = {
  success: <><path d="M9.866 12.095l-1.95-1.95a.462.462 0 00-.647.01l-.964.964a.46.46 0 00-.01.646l3.013 3.014a.787.787 0 001.106.008l.425-.425 4.854-4.853a.462.462 0 00.002-.659l-.964-.964a.468.468 0 00-.658.002l-4.207 4.207z"/></>,
  failed: <><path d="M11 9.38L8.798 7.178a.455.455 0 00-.65.006l-.964.965a.462.462 0 00-.006.65L9.38 11l-2.202 2.202a.455.455 0 00.006.65l.965.964a.462.462 0 00.65.006L11 12.62l2.202 2.202a.455.455 0 00.65-.006l.964-.965a.462.462 0 00.006-.65L12.62 11l2.202-2.202a.455.455 0 00-.006-.65l-.965-.964a.462.462 0 00-.65-.006L11 9.38z"/></>,
  running: <><path d="M11 4.714c3.457 0 6.286 2.829 6.286 6.286 0 3.457-2.829 6.286-6.286 6.286-2.043 0-3.929-1.1-5.186-2.672L11 11V4.714"/></>,
  pending: <><path d="M7.386 8.329c0-.315.157-.472.471-.472h1.414c.315 0 .472.157.472.472v5.342c0 .315-.157.472-.472.472H7.857c-.314 0-.471-.157-.471-.472V8.33m4.714 0c0-.315.157-.472.471-.472h1.415c.314 0 .471.157.471.472v5.342c0 .315-.157.472-.471.472H12.57c-.314 0-.471-.157-.471-.472V8.33"/></>,
  created: <><circle cx="11" cy="11" r="5.107"/></>,
  canceled: <><path d="M8.171 5.971l7.7 7.7a.76.76 0 010 1.1l-1.1 1.1a.76.76 0 01-1.1 0l-7.7-7.7a.76.76 0 010-1.1l1.1-1.1a.76.76 0 011.1 0"/></>,
  skipped: <><path d="M14.072 11.063l-2.82 2.82a.46.46 0 00-.001.652l.495.495a.457.457 0 00.653-.001l3.7-3.7a.46.46 0 00.001-.653l-.196-.196a.453.453 0 00-.03-.033l-3.479-3.479a.464.464 0 00-.654.007l-.548.548a.463.463 0 00-.007.654l2.886 2.886z"/><path d="M10.08 11.063l-2.819 2.82a.46.46 0 00-.002.652l.496.495a.457.457 0 00.652-.001l3.7-3.7a.46.46 0 00.002-.653l-.196-.196a.453.453 0 00-.03-.033l-3.48-3.479a.464.464 0 00-.653.007l-.548.548a.463.463 0 00-.007.654l2.886 2.886z"/></>,
  manual: <><path d="M16.5 11.99v-1.98l-1.238-.206c-.068-.273-.206-.546-.412-.956l.756-1.025-1.444-1.435-1.03.752a3.686 3.686 0 00-.963-.41L12.03 5.5h-1.994l-.206 1.23c-.343.068-.618.205-.962.41l-1.031-.752-1.444 1.435.687 1.025c-.206.341-.275.615-.412.956L5.5 9.941v1.981l1.237.205c.07.342.207.615.413.957l-.688 1.025 1.444 1.434 1.032-.683c.274.137.618.274.962.41l.206 1.23h2.063l.206-1.23c.344-.068.619-.205.963-.41l1.03.752 1.444-1.435-.756-1.025c.207-.341.344-.683.413-.956l1.031-.205zM11 13.017c-1.169 0-2.063-.889-2.063-2.05 0-1.162.894-2.05 2.063-2.05s2.063.888 2.063 2.05c0 1.161-.894 2.05-2.063 2.05z"/></>,
  scheduled: <><path d="M10.78 16.17a5.39 5.39 0 110-10.78 5.39 5.39 0 010 10.78zm0-1.54a3.85 3.85 0 100-7.7 3.85 3.85 0 000 7.7z"/><rect x="10.01" y="7.7" width="1.54" height="3.85" rx=".767"/><rect x="10.01" y="10.01" width="3.08" height="1.54" rx=".767"/></>,
  warning: <><path d="M9.429 5.5c0-.471.314-.786.785-.786h1.572c.471 0 .785.315.785.786v6.286c0 .471-.314.785-.785.785h-1.572c-.471 0-.785-.314-.785-.785V5.5m0 9.429c0-.472.314-.786.785-.786h1.572c.471 0 .785.314.785.786V16.5c0 .471-.314.786-.785.786h-1.572c-.471 0-.785-.315-.785-.786v-1.571"/></>,
  preparing: <><circle cx="11" cy="11" r="2" /><circle cx="16.5" cy="11" r="2" /><circle cx="5.5" cy="11" r="2" /></>,
};

// status → [color, icon, text]
const statuses = (): Record<string, [color: string, icon: string, text: string]> => ({
  success: ["success", "success", t("Passed")],
  failed: ["danger", "failed", t("Failed")],
  running: ["info", "running", t("Running")],
  pending: ["warning", "pending", t("Pending")],
  waiting_for_resource: ["warning", "pending", t("Waiting for a resource")],
  preparing: ["neutral", "preparing", t("Preparing")],
  created: ["neutral", "created", t("Created")],
  canceling: ["neutral", "canceled", t("Canceling")],
  canceled: ["neutral", "canceled", t("Canceled")],
  skipped: ["neutral", "skipped", t("Skipped")],
  manual: ["neutral", "manual", t("Manual")],
  scheduled: ["neutral", "scheduled", t("Delayed")],
  warning: ["warning", "warning", t("Passed with warnings")],
  play: ["neutral", "manual", t("Manual")],
});

/** A disc in a ring of the same color, both sized by the text around. */
const Glyph = ({ name }: { name: string }) => <span className="ci-disc" aria-hidden><svg viewBox="2 2 18 18">{glyphs[name]}</svg></span>;

export const statusOf = (x: { status: string; allow_failure?: boolean; detailed_status?: Pipeline["detailed_status"] }): string => (x.status === "failed" && x.allow_failure ? "warning" : x.detailed_status?.group === "success-with-warnings" ? "warning" : x.status);
export const isActive = (status: string) => ["running", "pending", "created", "preparing", "waiting_for_resource", "canceling"].includes(status);

interface StatusProps {
  status: string;
  to?: string;
  className: string;
  text?: boolean;
  title?: boolean;
  style?: CSSProperties;
}
const Status = ({ status, to, className, text, title, style }: StatusProps) => {
  const [kind, name, label] = statuses()[status] || statuses().created;
  const props = { className: `ci ci-${kind} ${className}`, title: title ? label : undefined, "aria-label": title ? label : undefined, style };
  const inside = <><Glyph name={name} />{text && <span>{label}</span>}</>;
  return to ? <Link {...props} to={to}>{inside}</Link> : <span {...props} role={title ? "img" : undefined}>{inside}</span>;
};

export const CiIcon = ({ status, to, size = 20 }: { status: string; to?: string; size?: number }) => <Status status={status} to={to} className="ci-icon" style={{ fontSize: size }} title />;

export const CiBadge = ({ status, to }: { status: string; to?: string }) => <Status status={status} to={to} className="ci-badge" text />;

/** A tag of a job or of a runner. With `to`, a list of runners, it leads to the ones which have it. */
export const RunnerTag = ({ tag, to }: { tag: string; to?: string | null | false }) => (to ? <Link className="badge badge-info" to={`${to}?${new URLSearchParams({ tag_list: tag })}`} title={t("Runners with this tag")}>{tag}</Link> : <Badge>{tag}</Badge>);
