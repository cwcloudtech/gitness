import { FiAlertCircle, FiCheck, FiCircle, FiClock, FiLoader, FiMinus, FiPause, FiPlay, FiSettings, FiSlash, FiX } from "react-icons/fi";
import { Link } from "react-router-dom";
import { t } from "../i18n";

// status → [color, icon, text]
const statuses = () => ({
  success: ["success", FiCheck, t("Passed")],
  failed: ["danger", FiX, t("Failed")],
  running: ["info", FiLoader, t("Running")],
  pending: ["warning", FiClock, t("Pending")],
  waiting_for_resource: ["warning", FiClock, t("Waiting for a resource")],
  preparing: ["neutral", FiClock, t("Preparing")],
  created: ["neutral", FiCircle, t("Created")],
  canceling: ["neutral", FiSlash, t("Canceling")],
  canceled: ["neutral", FiSlash, t("Canceled")],
  skipped: ["neutral", FiMinus, t("Skipped")],
  manual: ["neutral", FiSettings, t("Manual")],
  scheduled: ["neutral", FiPause, t("Delayed")],
  warning: ["warning", FiAlertCircle, t("Passed with warnings")],
  play: ["neutral", FiPlay, t("Manual")],
});

export const statusOf = (x) => (x.status === "failed" && x.allow_failure ? "warning" : x.detailed_status?.group === "success-with-warnings" ? "warning" : x.status);
export const isActive = (status) => ["running", "pending", "created", "preparing", "waiting_for_resource", "canceling"].includes(status);

const show = (Tag, props, status, inside) => <Tag {...props} className={`${props.className} ci-${status}`}>{inside}</Tag>;

export function CiIcon({ status, to, size = 20 }) {
  const [kind, Icon, text] = statuses()[status] || statuses().created;
  const props = { className: `ci-icon badge-${kind}`, style: { width: size, height: size }, title: text, "aria-label": text };
  return show(to ? Link : "span", to ? { ...props, to } : { ...props, role: "img" }, status, <Icon aria-hidden />);
}

export function CiBadge({ status, to }) {
  const [kind, Icon, text] = statuses()[status] || statuses().created;
  const props = { className: `badge badge-${kind}` };
  return show(to ? Link : "span", to ? { ...props, to } : props, status, <><Icon aria-hidden />{text}</>);
}
