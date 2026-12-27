import { useState } from "react";
import { Link } from "react-router-dom";
import { t } from "../i18n";
import { MAINTAINER, OWNER } from "../lib/access";
import { api } from "../lib/api";
import { usePage } from "../lib/page";
import { usePaged } from "../lib/useApi";
import type { GroupPage, ProjectPage } from "../routes";
import type { Project, Trigger } from "../types";
import { AiFixer } from "../ui/ai-switch";
import { Alert, Card, Loaded, PageHead, Time } from "../ui/bits";
import { Action, Button, CopyField } from "../ui/controls";
import { Form } from "../ui/form";
import { Runners } from "../ui/runners";
import { toast } from "../ui/toast";
import { Variables } from "../ui/variables";
import { Denied } from "./settings";

function Triggers({ scope }: { scope: string }) {
  const list = usePaged<Trigger[]>(`${scope}/triggers`, { per_page: 100 });
  const [adding, setAdding] = useState(false);
  const [made, setMade] = useState<Trigger | null>(null);
  return (
    <Card title={t("Pipeline trigger tokens")} sub={t("They start a pipeline from a script.")} flush actions={<Button small onClick={() => setAdding(!adding)}>{t("Add new token")}</Button>}>
      {adding && <div className="card-body"><Form submit={t("Create token")} onCancel={() => setAdding(false)} fields={[{ name: "description", label: t("Description"), required: true, autoFocus: true }]} onSubmit={async (form) => { setMade(await api.post<Trigger>(`${scope}/triggers`, form)); setAdding(false); list.reload(); }} /></div>}
      {made && <div className="card-body"><CopyField label={t("Token")} value={made.token} /><CopyField label="curl" value={`curl -X POST --form token=${made.token} --form ref=main ${window.location.origin}/api/v4${scope}/trigger/pipeline`} /></div>}
      <Loaded from={list} lines={2} empty={<p className="muted pad">{t("No trigger token.")}</p>}>
        {(rows) => <ul className="rows">{rows.map((x) => <li className="row" key={x.id}><div className="grow"><strong>{x.description}</strong> <span className="mono muted">{x.token?.slice(0, 8)}…</span></div><span className="muted">{x.last_used ? <>{t("Last used")} <Time at={x.last_used} /></> : t("Never used")}</span><Action small confirm={t("What uses this token can't start a pipeline anymore.")} run={async () => { await api.del(`${scope}/triggers/${x.id}`); list.reload(); }}>{t("Revoke")}</Action></li>)}</ul>}
      </Loaded>
    </Card>
  );
}

export function ProjectCi({ project, scope, at, name, level, reloadProject }: ProjectPage) {
  usePage([t("CI/CD settings"), name], { crumbs: [[t("Settings")], [t("CI/CD")]] });
  if (level < MAINTAINER) return <Denied />;
  const save = async (form: object) => {
    await api.put(scope, form);
    toast.ok(t("Changes successfully saved"));
    reloadProject();
  };
  return (
    <>
      <PageHead title={t("CI/CD settings")} />
      <Card title={t("General pipelines")}>
        <Form onSubmit={(form) => save({ ...form, build_timeout: Number(form.build_timeout) * 60, ci_default_git_depth: Number(form.ci_default_git_depth), auto_cancel_pending_pipelines: form.auto_cancel ? "enabled" : "disabled" })}
          values={{ public_jobs: project.public_jobs, auto_cancel: project.auto_cancel_pending_pipelines === "enabled", ci_config_path: project.ci_config_path || "", build_git_strategy: project.build_git_strategy, ci_default_git_depth: project.ci_default_git_depth, build_timeout: Math.round(project.build_timeout / 60), keep_latest_artifact: project.keep_latest_artifact }}
          fields={[
            { name: "public_jobs", label: t("Project-based pipeline visibility"), type: "checkbox", hint: t("Those who see the project also see its pipelines and its logs.") },
            { name: "auto_cancel", label: t("Auto-cancel redundant pipelines"), type: "checkbox", hint: t("A new push cancels the older pipelines of the branch.") },
            { name: "keep_latest_artifact", label: t("Keep artifacts from most recent successful jobs"), type: "checkbox" },
            { name: "ci_config_path", label: t("CI/CD configuration file"), placeholder: ".gitness-ci.yml", className: "mono", hint: <>{t("Empty: .gitness-ci.yml, else .gitlab-ci.yml. Otherwise a file of the project (ci/main.yml), of another project (ci.yml@group/project, or ci.yml@group/project:branch), or the address of a file (https://example.com/ci.yml).")} <Link to={`${at}/ci/editor`}>{t("Pipeline editor")}</Link></> },
            { name: "build_git_strategy", label: t("Git strategy"), type: "select", options: [["fetch", "git fetch"], ["clone", "git clone"]] },
            { name: "ci_default_git_depth", label: t("Git shallow clone"), type: "number", min: 0, max: 1000, hint: t("The number of commits to fetch, 0 for all of them.") },
            { name: "build_timeout", label: t("Timeout (minutes)"), type: "number", min: 10 },
          ]} />
      </Card>
      <Card title={t("Auto DevOps")}>
        <Form<Pick<Project, "auto_devops_enabled" | "auto_devops_deploy_strategy">> onSubmit={save} values={{ auto_devops_enabled: project.auto_devops_enabled, auto_devops_deploy_strategy: project.auto_devops_deploy_strategy }}
          fields={(form) => [
            { name: "auto_devops_enabled", label: t("Default to Auto DevOps pipeline"), type: "checkbox", hint: t("Builds, tests and deploys the project when it has no CI/CD configuration file.") },
            form.auto_devops_enabled && { name: "auto_devops_deploy_strategy", label: t("Deployment strategy"), type: "radio", options: [["continuous", t("Continuous deployment to production")], ["timed_incremental", t("Continuous deployment to production using timed incremental rollout")], ["manual", t("Automatic deployment to staging, manual deployment to production")]] },
          ]} />
      </Card>
      {level >= OWNER && <AiFixer scope={scope} />}
      <Runners to={`${at}/runners`} path={`${scope}/runners`} owner={{ runner_type: "project_type", project_id: project.id }} />
      <Card><Form onSubmit={save} values={{ shared_runners_enabled: project.shared_runners_enabled, group_runners_enabled: project.group_runners_enabled }} fields={[{ name: "shared_runners_enabled", label: t("Turn on instance runners for this project"), type: "checkbox" }, { name: "group_runners_enabled", label: t("Turn on group runners for this project"), type: "checkbox" }]} /></Card>
      <Variables path={`${scope}/variables`} environments />
      <Triggers scope={scope} />
    </>
  );
}

export function GroupCi({ scope, name, level, at, group }: GroupPage) {
  usePage([t("CI/CD settings"), name], { crumbs: [[t("Settings")], [t("CI/CD")]] });
  if (level < MAINTAINER) return <Denied />;
  return <><PageHead title={t("CI/CD settings")}><Button to={`${at}/runners`}>{t("Runners")}</Button></PageHead><Alert>{t("Every project of {name} gets these variables.", { name: group.name })}</Alert><Variables path={`${scope}/variables`} />{level >= OWNER && <AiFixer scope={scope} group />}</>;
}

/** The runners that a project may use. */
export function ProjectRunners({ scope, at, name, level, project }: ProjectPage) {
  usePage([t("Runners"), name], { crumbs: [[t("Settings")], [t("Runners")]] });
  if (level < MAINTAINER) return <Denied />;
  return <><PageHead title={t("Runners")} /><Runners filtered to={`${at}/runners`} path={`${scope}/runners`} owner={{ runner_type: "project_type", project_id: project.id }} /></>;
}

export function GroupRunners({ scope, at, name, level, group }: GroupPage) {
  usePage([t("Runners"), name], { crumbs: [[t("Settings")], [t("Runners")]] });
  if (level < MAINTAINER) return <Denied />;
  return <><PageHead title={t("Runners")} /><Runners filtered to={`${at}/runners`} path={`${scope}/runners`} owner={{ runner_type: "group_type", group_id: group.id }} /></>;
}
