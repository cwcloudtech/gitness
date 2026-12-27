import { t } from "../i18n";
import { useApi } from "../lib/useApi";
import type { AIFix } from "../types";
import { Badge, Card, Time, UserLink } from "./bits";
import { Markdown } from "./Markdown";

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
