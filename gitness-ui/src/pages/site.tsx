import { FiExternalLink, FiGlobe } from "react-icons/fi";
import { Link } from "react-router-dom";
import { t } from "../i18n";
import { MAINTAINER } from "../lib/access";
import { api, enc } from "../lib/api";
import { bytes } from "../lib/format";
import { usePage } from "../lib/page";
import { useApi } from "../lib/useApi";
import type { ProjectPage } from "../routes";
import type { PagesDeployment, PagesDomain, PagesSite, Project } from "../types";
import { Alert, Badge, Card, Loaded, PageHead, Time } from "../ui/bits";
import { Action, Button, CopyField, Select } from "../ui/controls";
import { Form } from "../ui/form";
import { Markdown } from "../ui/Markdown";
import { attempt } from "../ui/toast";
import { NotReady } from "./artifacts";

const example = `\`\`\`yaml
pages:
  script:
    - npm ci
    - npm run build
  artifacts:
    paths: [public]
  rules:
    - if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH
\`\`\``;

interface RowProps {
  of: PagesDeployment;
  page: ProjectPage;
  change: (site: PagesSite) => void;
}

/** A deployment: it's online, or it can be put back. */
function Row({ of: d, page: { scope, at, level }, change }: RowProps) {
  const path = `/v1${scope}/pages/deployments/${d.id}`;
  const manages = level >= MAINTAINER;
  const name = d.path_prefix || t("Website");
  return (
    <li className="row">
      <FiGlobe aria-hidden />
      <div className="grow">
        <div className="row-title">{d.online && d.url ? <a href={`${d.url}/`} target="_blank" rel="noopener noreferrer">{name}</a> : <strong>{name}</strong>}{d.online ? <Badge kind="success">{t("Online")}</Badge> : <Badge>{t("Offline")}</Badge>}</div>
        <div className="row-sub muted">
          <span className="mono">{d.ref}</span>
          {d.job_id && <Link to={`${at}/jobs/${d.job_id}`}>#{d.job_id}</Link>}
          <span>{bytes(d.size)}</span>
          <Time at={d.created_at} />
          {d.online && d.expires_at && <span>{t("Expires")} <Time at={d.expires_at} /></span>}
        </div>
      </div>
      {manages && (
        <div className="actions">
          {d.online ? <Action small confirm={t("It's taken offline at once. You can put it back for 3 days.")} done={t("Website successfully taken offline")} run={async () => change(await api.del<PagesSite>(path))}>{t("Take offline")}</Action>
            : <Action small confirm={t("It takes the place of the one which is online at this address.")} confirmLabel={t("Put back online")} kind="confirm" done={t("Website successfully put back online")} run={async () => change(await api.post<PagesSite>(`${path}/restore`))}>{t("Put back online")}</Action>}
        </div>
      )}
    </li>
  );
}

/** The domains which the users bring. */
function Domains({ scope }: { scope: string }) {
  const path = `${scope}/pages/domains`;
  const list = useApi<PagesDomain[]>(path);
  return (
    <Card title={t("Domains")} sub={t("Your own domain opens this website once its DNS leads to Gitness, its TXT record is there, and the proxy in front of Gitness has a certificate for it.")}>
      <Loaded from={list} lines={2}>
        {(rows) => (
          <>
            {rows.length > 0 && (
              <ul className="rows">
                {rows.map((d) => (
                  <li className="row" key={d.domain}>
                    <div className="grow">
                      <div className="row-title"><a href={d.url} target="_blank" rel="noopener noreferrer">{d.domain}</a>{d.verified ? <Badge kind="success">{t("Verified")}</Badge> : <Badge kind="warning">{t("Not verified")}</Badge>}</div>
                      {!d.verified && <><CopyField label={t("Name of the TXT record")} value={d.verification_record} /><CopyField label={t("Value of the TXT record")} value={d.verification_value} /></>}
                    </div>
                    <div className="actions">
                      {!d.verified && <Action small done="" run={async () => { const x = await api.put<PagesDomain>(`${path}/${enc(d.domain)}/verify`); list.reload(); if (!x.verified) throw new Error(t("The TXT record isn't there yet. The DNS may take a while.")); }}>{t("Verify")}</Action>}
                      <Action small confirm={t("{name} doesn't lead to this website anymore.", { name: d.domain })} done={t("Domain successfully removed")} run={async () => { await api.del(`${path}/${enc(d.domain)}`); list.reload(); }}>{t("Remove")}</Action>
                    </div>
                  </li>
                ))}
              </ul>
            )}
            <Form<{ domain: string }> key={rows.length} submit={t("Add a domain")} done={t("Domain successfully added")} onSubmit={async (form) => { await api.post(path, form); list.reload(); }}
              fields={[{ name: "domain", label: t("Domain"), required: true, placeholder: "www.example.com", dir: "ltr", autoComplete: "off" }]} />
          </>
        )}
      </Loaded>
    </Card>
  );
}

/** Deploy > Pages: the website of a project. */
export function Site(page: ProjectPage) {
  const { scope, at, name, level, reloadProject } = page;
  const title = "Pages";
  usePage([title, name], { crumbs: [[title]] });
  const site = useApi<PagesSite>(`/v1${scope}/pages`);
  const access = (pages_access_level: string) => attempt(async () => {
    await api.put<Project>(scope, { pages_access_level });
    site.reload();
    reloadProject();
  }, t("Changes successfully saved"));
  return (
    <>
      <PageHead title={title} sub={t("The website of the project: a job publishes it.")} />
      <Loaded from={site}>
        {(s) => {
          const main = s.deployments.find((d) => d.online && !d.path_prefix);
          return (
            <>
              {!s.configured && <Alert kind="warning">{t("This instance has no domain for the websites: they are published, but nobody can open them. An administrator sets GITNESS_PAGES_URL.")}</Alert>}
              {!s.ready && <NotReady page={page} kind="pages" />}
              {s.configured && s.access_level !== "disabled" && !s.served && <Alert kind="warning">{t("All the websites of this instance have the same host: only the ones which everyone can read are served.")}</Alert>}
              {s.problem && <Alert kind="danger">{t("The last website wasn't published:")} {s.problem.message}. <Link to={`${at}/jobs/${s.problem.job_id}`}>#{s.problem.job_id}</Link></Alert>}
              <Card title={t("Website")}>
                {main && s.served && s.url ? <><CopyField label={t("Address")} value={s.url} /><p><Button kind="confirm" icon={FiExternalLink} href={s.url} target="_blank" rel="noopener noreferrer">{t("Open the site")}</Button></p></>
                  : !main && <><p>{t("Nothing is published yet. Add this job to the CI/CD configuration file: the directory public of its artifacts becomes the website.")}</p><Markdown text={example} /></>}
                {level >= MAINTAINER && (
                  <div className="field">
                    <label htmlFor="pages-access">{t("Who can read it")}</label>
                    <Select id="pages-access" value={s.access_level} onChange={access} options={[["public", t("Everyone, even without an account")], ["enabled", t("Everyone with access")], ["private", t("Only project members")], ["disabled", t("Disabled")]]} />
                  </div>
                )}
              </Card>
              {s.deployments.length > 0 && <Card title={t("Deployments")} count={s.deployments.length} flush><ul className="rows">{s.deployments.map((d) => <Row key={d.id} of={d} page={page} change={site.setData} />)}</ul></Card>}
              {level >= MAINTAINER && s.configured && <Domains scope={scope} />}
            </>
          );
        }}
      </Loaded>
    </>
  );
}
