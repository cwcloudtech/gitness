import { Link } from "react-router-dom";
import { t } from "../i18n";
import { api } from "../lib/api";
import { useApi } from "../lib/useApi";
import type { AIPipelineFix, AIFix } from "../types";
import { Alert, Badge, Card, Failure, Time, UserLink } from "./bits";
import { Form } from "./form";
import { Markdown } from "./Markdown";

const problems = (): Record<string, string> => ({
  nobody: t("The account of this person isn't active any more: an owner has to switch it on again."),
  not_owner: t("This person isn't an owner any more: an owner has to switch it on again."),
  no_harness: t("This person has no AI subscription with the code harness any more."),
});

/** Whether the failed pipelines of a project or of a group go to the code harness of an owner. */
export function AiFixer({ scope, group }: { scope: string; group?: boolean }) {
  const path = `/v1${scope}/ai_pipeline_fix`;
  const { data: s, setData, error } = useApi<AIPipelineFix>(path);
  if (error) return <Failure error={error} />;
  if (!s) return null;
  const save = async ({ mode }: { mode: string }) => setData(mode === "inherited" ? await api.del<AIPipelineFix>(path) : await api.put<AIPipelineFix>(path, { enabled: mode === "on" }));
  return (
    <Card title={t("AI pipeline fix")} sub={t("When a pipeline fails, its logs go to your code assistant. It opens a merge request which corrects the error, or repairs the machine with one of its MCP tools, for example when its disk is full. When it can't, it opens an issue with what it found.")}>
      {!s.own && s.inherited_from && <p>{s.enabled ? t("Switched on by the group {group}", { group: s.inherited_from }) : t("Switched off by the group {group}", { group: s.inherited_from })}</p>}
      {s.enabled && s.user && <p>{t("With the subscription and the rights of")} <UserLink user={s.user} /></p>}
      {s.problem && <Alert kind="warning">{problems()[s.problem]}</Alert>}
      <Form<{ mode: string }> key={`${s.own}-${s.enabled}`} onSubmit={save} done={t("Changes successfully saved")} values={{ mode: s.own ? (s.enabled ? "on" : "off") : "inherited" }}
        fields={[{
          name: "mode", label: t("Failed pipelines"), type: "radio", options: [
            ["inherited", t("Inherited"), t("The setting of the closest group which has chosen, or else off.")],
            ["on", t("Fix them with my code assistant"), group ? t("The projects and the subgroups without a setting of their own follow it.") : t("It needs an AI subscription with the code harness switched on.")],
            ["off", t("Off")],
          ],
        }]}>
        <p className="muted">{t("The assistant works with your rights, and doesn't ask before it acts. Those who can run a job can write in its log: only switch it on for people whom you trust.")} <Link to="/-/user_settings/ai_subscriptions">{t("AI subscriptions")}</Link></p>
      </Form>
    </Card>
  );
}

/** What the code assistant did after the failure of a pipeline. */
export function AiFixes({ scope, id }: { scope: string; id: string }) {
  const [last] = useApi<AIFix[]>(`/v1${scope}/pipelines/${id}/ai_fixes`, {}, { poll: 10000 }).data || [];
  if (!last) return null;
  const working = last.status === "pending" || last.status === "running";
  return (
    <Card title={<>{t("AI pipeline fix")} {working ? <Badge kind="info">{t("Working")}</Badge> : last.status === "failed" ? <Badge kind="danger">{t("Failed")}</Badge> : <Badge kind="success">{t("Finished")}</Badge>}</>}
      sub={<>{last.user && <><UserLink user={last.user} /> · </>}<Time at={last.finished_at || last.created_at} /></>}>
      {working ? <p className="muted">{t("The code assistant is looking at the logs. It may take several minutes.")}</p> : <Markdown text={last.answer} />}
    </Card>
  );
}
