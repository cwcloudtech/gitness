import { Link, useNavigate } from "react-router-dom";
import { t } from "../i18n";
import { duration } from "../lib/format";
import { usePage } from "../lib/page";
import type { Crumb } from "../lib/page";
import { useApi, usePaged } from "../lib/useApi";
import type { AddressParams } from "../routes";
import type { Job, Project, With } from "../types";
import { Badge, Card, Empty, Loaded, PageHead, Pager, Time } from "../ui/bits";
import { CiBadge, RunnerTag } from "../ui/ci";
import { kinds, Owners, RunnerActions, state } from "../ui/runners";
import type { Runner as RunnerData } from "../ui/runners";

type RunnerJob = With<Job, { project: Pick<Project, "id" | "name" | "path_with_namespace"> }>;

/** A runner and what it did: in the administration, or in a project or a group (`at`) for the owners of the runner. */
export function Runner({ id, at, name }: Pick<AddressParams, "id"> & { at?: string; name?: string }) {
  const list = at ? `${at}/runners` : "/admin/runners";
  usePage([`#${id}`, t("Runners"), name || t("Admin area")], { crumbs: [...(at ? [] : [[t("Admin area"), "/admin"]] satisfies Crumb[]), [t("Runners"), list], [`#${id}`]] });
  const navigate = useNavigate();
  const runner = useApi<RunnerData>(`/runners/${id}`, undefined, { poll: 10000 });
  const jobs = usePaged<RunnerJob[]>(runner.data?.user_is_owner && `/runners/${id}/jobs`, {}, { poll: 10000 });
  return (
    <Loaded from={runner}>
      {(r) => {
        const [kind, text] = state(r);
        if (!r.user_is_owner) return <Empty title={t("Only an administrator or an owner of the runner sees this page")} />;
        return (
          <>
            <PageHead title={`#${r.id} ${r.description || r.name || ""}`} sub={<span className="badges"><Badge kind={kind}>{text}</Badge><Badge>{kinds()[r.runner_type]}</Badge>{r.paused && <Badge kind="warning">{t("Paused")}</Badge>}</span>}>
              <RunnerActions runner={r} onChange={runner.reload} onDelete={() => navigate(list)} />
            </PageHead>
            <Card title={t("Details")}><dl className="facts">
              <dt>{t("Tags")}</dt><dd className="badges">{r.tag_list.length ? r.tag_list.map((x) => <RunnerTag key={x} tag={x} to={list} />) : "—"}</dd>
              <dt>{t("Run untagged jobs")}</dt><dd>{r.run_untagged ? t("Yes") : t("No")}</dd>
              {r.runner_type === "project_type" && <><dt>{t("Lock to current projects")}</dt><dd>{r.locked ? t("Yes") : t("No")}</dd></>}
              <dt>{t("Maximum job timeout")}</dt><dd>{duration(r.maximum_timeout) || "—"}</dd>
              <dt>{t("Version")}</dt><dd>{[r.version, r.platform && `${r.platform}/${r.architecture}`].filter(Boolean).join(" · ") || "—"}</dd>
              <dt>{t("IP address")}</dt><dd>{r.ip_address || "—"}</dd>
              <dt>{t("Last contact")}</dt><dd>{r.contacted_at ? <Time at={r.contacted_at} /> : t("Never")}</dd>
              <dt>{t("Created")}</dt><dd>{r.created_at && <Time at={r.created_at} />} {r.created_by && <Link to={at ? `/${r.created_by.username}` : `/admin/users/${r.created_by.username}`}>{r.created_by.name}</Link>}</dd>
            </dl></Card>
            {r.runner_type !== "instance_type" && <Owners runner={r} onChange={runner.setData} />}
            <Card title={t("Jobs")} count={jobs.page?.total} flush>
              <Loaded from={jobs} lines={3} empty={<Empty title={t("No job here")} />}>
                {(rows) => (
                  <ul className="rows">
                    {rows.map((j) => {
                      const its = `/${j.project.path_with_namespace}`;
                      return (
                        <li className="row" key={j.id}>
                          <CiBadge status={j.status} to={`${its}/-/jobs/${j.id}`} />
                          <div className="grow"><div className="row-title"><Link to={`${its}/-/jobs/${j.id}`}>{j.name}</Link></div><div className="row-sub muted"><Link to={its}>{j.project.path_with_namespace}</Link><Link to={`${its}/-/pipelines/${j.pipeline.id}`}>{t("Pipeline")} #{j.pipeline.id}</Link>{j.duration != null && <span>{duration(j.duration)}</span>}</div></div>
                          <span className="muted"><Time at={j.started_at || j.created_at} /></span>
                        </li>
                      );
                    })}
                  </ul>
                )}
              </Loaded>
              <Pager page={jobs.page} />
            </Card>
          </>
        );
      }}
    </Loaded>
  );
}
