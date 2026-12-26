import { useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { t, tn } from "../i18n";
import { DEVELOPER } from "../lib/access";
import { api } from "../lib/api";
import { encPath } from "../lib/format";
import { usePage } from "../lib/page";
import { useApi } from "../lib/useApi";
import type { ProjectPage } from "../routes";
import type { Project, ScionBranch, ScionChange } from "../types";
import { Alert, Badge, Card, Empty, Loaded, PageHead, Skeleton, Time } from "../ui/bits";
import { Action, CopyButton } from "../ui/controls";
import { Form } from "../ui/form";

/** The changes which were sent with a scion client, and which wait for a merge request. */
export function Changes({ project, scope, at, name, level }: ProjectPage) {
  usePage([t("Changes to review"), name], { crumbs: [[t("Merge requests"), `${at}/merge_requests`], [t("Changes to review")]] });
  const navigate = useNavigate();
  const changes = useApi<ScionChange[]>(project.repository_type === "scion" && `${scope}/scion/changes`);
  if (project.repository_type !== "scion") return <Empty title={t("This project uses git: its changes are in its branches.")} />;
  const open = (change: ScionChange) => async () => {
    const { branch } = await api.post<ScionBranch>(`${scope}/scion/changes/${change.change_id}/branch`);
    navigate(`${at}/merge_requests/new?source_branch=${encPath(branch)}&target_branch=${encPath(project.default_branch)}&${encodeURIComponent("merge_request[title]")}=${encodeURIComponent(change.title || "")}`);
  };
  return (
    <>
      <PageHead title={t("Changes to review")} sub={t("What was sent with a scion client and isn't on a branch yet. A merge request brings a change with the ones below it, and follows its new revisions.")} />
      <Loaded from={changes} empty={<Empty title={t("No change waits")}>{t("The changes sent by gitness scion commit appear here.")}</Empty>}>
        {(list) => (
          <ul className="rows">
            {list.map((c) => (
              <li className="row" key={c.change_id}>
                <div className="grow">
                  <div className="row-title"><Link to={`${at}/commit/${c.commit_id}`}>{c.title || c.change_id.slice(0, 12)}</Link>{c.revisions > 1 && <Badge>{tn(c.revisions, "{n} revision", "{n} revisions")}</Badge>}</div>
                  <div className="row-sub muted"><span className="mono">{c.change_id.slice(0, 12)}</span><CopyButton text={c.change_id} /><span>{c.author_name}</span><span>{tn(c.files_count, "{n} file", "{n} files")}</span><Time at={c.created_at} /></div>
                </div>
                {level >= DEVELOPER && <div className="actions"><Action small run={open(c)} done="">{t("Create merge request")}</Action></div>}
              </li>
            ))}
          </ul>
        )}
      </Loaded>
    </>
  );
}

interface DeviceValues {
  user_code: string;
  project: number;
}

/** Where a person signs in the scion client of a terminal. */
export function Device() {
  usePage(t("Sign in a scion client"), { crumbs: [[t("Sign in a scion client")]] });
  const [query] = useSearchParams();
  const [answer, setAnswer] = useState("");
  const projects = useApi<Pick<Project, "id" | "path_with_namespace">[]>("/projects", { repository_type: "scion", membership: true, per_page: 100, simple: true, order_by: "last_activity_at" });
  if (projects.loading) return <Skeleton />;
  const list = projects.data || [];
  if (answer) return <><PageHead title={t("Sign in a scion client")} /><Card><Alert kind={answer === "ok" ? "success" : "info"}>{answer === "ok" ? t("The client is signed in: go back to your terminal.") : t("The client was refused.")}</Alert></Card></>;
  const send = async (form: DeviceValues, project?: number) => {
    await api.post("/v1/scion/device", { user_code: form.user_code.trim().toUpperCase(), ...(project && { project }) });
    setAnswer(project ? "ok" : "no");
  };
  return (
    <>
      <PageHead title={t("Sign in a scion client")} sub={t("The client will work on this project with your rights. Only go on if you've just started it yourself.")} />
      <Card>
        {!list.length ? <Empty title={t("You're not a member of any scion project")} /> : (
          <Form quiet submit={t("Allow")} values={{ user_code: query.get("user_code") || "", project: list[0].id }} onSubmit={(form) => send(form, form.project)}
            fields={[
              { name: "user_code", label: t("Code shown by the client"), required: true, autoFocus: true, autoComplete: "off", placeholder: "XXXX-XXXX" },
              { name: "project", label: t("Project"), type: "select", required: true, options: list.map((p) => [p.id, p.path_with_namespace]) },
            ]} />
        )}
      </Card>
    </>
  );
}
