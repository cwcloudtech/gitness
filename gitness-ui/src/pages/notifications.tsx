import { Link } from "react-router-dom";
import { t } from "../i18n";
import { api } from "../lib/api";
import { usePage } from "../lib/page";
import { session } from "../lib/session";
import { useApi } from "../lib/useApi";
import type { NotificationException, NotificationSettings } from "../types";
import { Alert, Card, Empty, Loaded, PageHead } from "../ui/bits";
import { Field } from "../ui/form";
import { NotificationPicker, levelNames } from "../ui/notifications";
import { attempt } from "../ui/toast";

export function Notifications() {
  const title = t("Notifications");
  usePage([title, t("User settings")], { crumbs: [[t("User settings"), "/-/user_settings/profile"], [title]] });
  const { config } = session.use();
  const mine = useApi<NotificationSettings>("/notification_settings");
  const others = useApi<NotificationException[]>("/v1/notification_settings");
  const save = (body: Partial<NotificationSettings>) => attempt(async () => { await api.put("/notification_settings", body); mine.reload(); }, t("Changes successfully saved"));
  return (
    <>
      <PageHead title={title} sub={t("Which e-mails you receive.")} />
      {!config.mail_enabled && <Alert kind="warning">{t("This instance doesn't send e-mails yet: an administrator has to set a provider.")}</Alert>}
      <Loaded from={mine} lines={4}>
        {(x) => (
          <Card title={t("My general choice")}>
            <div className="form">
              <div className="field"><span className="field-label">{t("Send me e-mails about")}</span><NotificationPicker small={false} onChange={mine.reload} /></div>
              <Field type="select" label={t("Address for the notifications")} value={x.notification_email} onChange={(v) => save({ notification_email: v })} options={x.emails.map((e) => [e, e])} />
              <Field type="checkbox" label={t("Also about what I do myself")} value={x.notified_of_own_activity} onChange={(v) => save({ notified_of_own_activity: v })} />
            </div>
          </Card>
        )}
      </Loaded>
      <Card title={t("Groups and projects with their own level")} count={others.data?.length} flush>
        <Loaded from={others} lines={2} empty={<Empty title={t("They all follow your general choice")}>{t("Change it with the bell on the page of a group or a project.")}</Empty>}>
          {(rows) => (
            <ul className="rows">
              {rows.map((r) => (
                <li className="row" key={`${r.kind}${r.id}`}>
                  <div className="grow"><Link to={r.kind === "group" ? `/groups/${r.path}` : `/${r.path}`}>{r.name}</Link><p className="muted">{r.kind === "group" ? t("Group") : t("Project")} · {levelNames()[r.level]}</p></div>
                  <NotificationPicker path={`/${r.kind}s/${r.id}`} onChange={others.reload} />
                </li>
              ))}
            </ul>
          )}
        </Loaded>
      </Card>
    </>
  );
}
