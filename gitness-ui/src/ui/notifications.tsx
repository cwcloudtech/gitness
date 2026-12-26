import { useState } from "react";
import { FiBell, FiBellOff } from "react-icons/fi";
import { t } from "../i18n";
import { api } from "../lib/api";
import { useApi } from "../lib/useApi";
import type { NotificationSettings, With } from "../types";
import { Dropdown, MenuItem, Modal } from "./controls";
import { Form } from "./form";
import { attempt } from "./toast";

export type NotificationLevel = NotificationSettings["level"];
/** The events are only there for the level custom. */
type Settings = With<NotificationSettings, { events?: Record<string, boolean> }>;

export const levelNames = (): Record<NotificationLevel, string> => ({ global: t("My general choice"), watch: t("Everything"), participating: t("What I take part in"), mention: t("When I'm mentioned"), disabled: t("Nothing"), custom: t("Custom") });

const levelHints = (): Record<NotificationLevel, string> => ({
  global: t("The level of your notification settings."),
  watch: t("Every activity."),
  participating: t("What you started, what you commented on, what is assigned to you."),
  mention: t("Only when someone writes your @username or assigns you."),
  disabled: t("No e-mail, except for what you follow."),
  custom: t("What you take part in, and the events you pick."),
});

const events = (): [string, string][] => [
  ["new_issue", t("New issue")],
  ["close_issue", t("Closed issue")],
  ["reopen_issue", t("Reopened issue")],
  ["reassign_issue", t("Issue assigned to someone else")],
  ["issue_due", t("Issue due tomorrow")],
  ["new_merge_request", t("New merge request")],
  ["push_to_merge_request", t("Commits pushed to a merge request")],
  ["close_merge_request", t("Closed merge request")],
  ["reopen_merge_request", t("Reopened merge request")],
  ["reassign_merge_request", t("Merge request assigned to someone else")],
  ["change_reviewer_merge_request", t("Reviewers changed")],
  ["merge_when_pipeline_succeeds", t("Merge asked for once the checks pass")],
  ["merge_merge_request", t("Merged merge request")],
  ["new_note", t("New comment")],
  ["failed_pipeline", t("Failed pipeline (mine)")],
  ["fixed_pipeline", t("Fixed pipeline (mine)")],
  ["success_pipeline", t("Successful pipeline (mine)")],
  ["new_release", t("New release")],
];

interface NotificationPickerProps {
  path?: string;
  small?: boolean;
  onChange?: () => void;
}

/** The level of the e-mails about a project or a group, or the general one when path is empty. */
export function NotificationPicker({ path = "", small = true, onChange }: NotificationPickerProps) {
  const url = `${path}/notification_settings`;
  const now = useApi<Settings>(url);
  const [custom, setCustom] = useState(false);
  if (!now.data) return null;
  const { level, events: chosen = {} } = now.data;
  const names = (Object.entries(levelNames()) as [NotificationLevel, string][]).filter(([k]) => path || k !== "global");
  const hints = levelHints();
  const save = async (body: { level: NotificationLevel }) => {
    await api.put(url, body);
    now.reload();
    onChange?.();
  };
  const title = t("E-mails: {level}", { level: levelNames()[level] });
  return (
    <>
      <Dropdown small={small} icon={level === "disabled" ? FiBellOff : FiBell} label={path ? undefined : levelNames()[level]} title={title} align={path ? "right" : "left"} panelClass="panel-levels">
        {names.map(([key, name]) => (
          <MenuItem key={key} active={key === level} onClick={() => (key === "custom" ? setCustom(true) : attempt(() => save({ level: key })))}>{name}<small>{hints[key]}</small></MenuItem>
        ))}
      </Dropdown>
      {custom && (
        <Modal title={t("Custom notifications")} onClose={() => setCustom(false)}>
          <Form onCancel={() => setCustom(false)}
            values={{ picked: level === "custom" ? Object.keys(chosen).filter((k) => chosen[k]) : ["failed_pipeline", "fixed_pipeline"] }}
            fields={[{ name: "picked", type: "check-list", label: t("Also send me an e-mail about:"), options: events() }]}
            onSubmit={async ({ picked }: { picked: string[] }) => { await save({ level: "custom", ...Object.fromEntries(events().map(([k]) => [k, picked.includes(k)])) }); setCustom(false); }} />
        </Modal>
      )}
    </>
  );
}
