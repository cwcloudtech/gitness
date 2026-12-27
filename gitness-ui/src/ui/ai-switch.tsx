import type { ReactNode } from "react";
import { Link } from "react-router-dom";
import { t } from "../i18n";
import { api } from "../lib/api";
import { useApi } from "../lib/useApi";
import type { AIAutoDev, AIPipelineFix } from "../types";
import { Alert, Card, Failure, UserLink } from "./bits";
import { Form } from "./form";

const problems = (): Record<string, string> => ({
  nobody: t("The account of this person isn't active any more: an owner has to switch it on again."),
  not_owner: t("This person isn't an owner any more: an owner has to switch it on again."),
  no_harness: t("This person has no AI subscription with the code harness any more."),
});

interface AiSwitchProps {
  path: string;
  group?: boolean;
  title: string;
  sub: string;
  label: string;
  on: string;
  children: ReactNode;
}

/** A work which an owner hands to their code harness, for a project or for a group. */
function AiSwitch({ path, group, title, sub, label, on, children }: AiSwitchProps) {
  const { data: s, setData, error } = useApi<AIPipelineFix | AIAutoDev>(path);
  if (error) return <Failure error={error} />;
  if (!s) return null;
  const save = async ({ mode }: { mode: string }) => setData(mode === "inherited" ? await api.del<AIPipelineFix>(path) : await api.put<AIPipelineFix>(path, { enabled: mode === "on" }));
  return (
    <Card title={title} sub={sub}>
      {!s.own && s.inherited_from && <p>{s.enabled ? t("Switched on by the group {group}", { group: s.inherited_from }) : t("Switched off by the group {group}", { group: s.inherited_from })}</p>}
      {s.enabled && s.user && <p>{t("With the subscription and the rights of")} <UserLink user={s.user} /></p>}
      {s.problem && <Alert kind="warning">{problems()[s.problem]}</Alert>}
      <Form<{ mode: string }> key={`${s.own}-${s.enabled}`} onSubmit={save} done={t("Changes successfully saved")} values={{ mode: s.own ? (s.enabled ? "on" : "off") : "inherited" }}
        fields={[{
          name: "mode", label, type: "radio", options: [
            ["inherited", t("Inherited"), t("The setting of the closest group which has chosen, or else off.")],
            ["on", on, group ? t("The projects and the subgroups without a setting of their own follow it.") : t("It needs an AI subscription with the code harness switched on.")],
            ["off", t("Off")],
          ],
        }]}>
        <p className="muted">{children} <Link to="/-/user_settings/ai_subscriptions">{t("AI subscriptions")}</Link></p>
      </Form>
    </Card>
  );
}

interface ScopeProps {
  scope: string;
  group?: boolean;
}

/** Whether the failed pipelines go to the code harness of an owner. */
export const AiFixer = ({ scope, group }: ScopeProps) => (
  <AiSwitch path={`/v1${scope}/ai_pipeline_fix`} group={group} title={t("AI pipeline fix")} label={t("Failed pipelines")} on={t("Fix them with my code assistant")}
    sub={t("When a pipeline fails, its logs go to your code assistant. It opens a merge request which corrects the error, or repairs the machine with one of its MCP tools, for example when its disk is full. When it can't, it opens an issue with what it found.")}>
    {t("The assistant works with your rights, and doesn't ask before it acts. Those who can run a job can write in its log: only switch it on for people whom you trust.")}
  </AiSwitch>
);

/** Whether the open issues with the label "todo" go to the code harness of an owner. */
export const AiDev = ({ scope, group }: ScopeProps) => (
  <AiSwitch path={`/v1${scope}/ai_auto_dev`} group={group} title={t("AI auto dev")} label={t("Open issues with the label todo")} on={t("Develop them with my code assistant")}
    sub={t("Your code assistant works on the open issues which have the label todo, also on those which already have it. With its merge request, the label becomes doing. When it has questions, it asks them in a comment: answer with !ai-code.")}>
    {t("The assistant works with your rights and your subscription, and doesn't ask before it begins. Only the developers of the project can put a label: read the issue before, someone else may have written it.")}
  </AiSwitch>
);
