import { useState } from "react";
import type { ReactNode } from "react";
import { FiFileText, FiPlus, FiRefreshCw } from "react-icons/fi";
import { Link, useNavigate } from "react-router-dom";
import type { NavigateFunction } from "react-router-dom";
import { t } from "../i18n";
import { DEVELOPER, MAINTAINER } from "../lib/access";
import { api, enc } from "../lib/api";
import { encPath } from "../lib/format";
import { usePage } from "../lib/page";
import { useApi } from "../lib/useApi";
import type { GroupPage, ProjectPage } from "../routes";
import type { Group, GroupSkill, GroupSkillConfig, Project, Skill, SkillConfig, SkillSync } from "../types";
import { Alert, Badge, Card, Empty, Failure, Loaded, PageHead, Skeleton, Time } from "../ui/bits";
import CodeArea from "../ui/CodeArea";
import { Action, Button } from "../ui/controls";
import { Form } from "../ui/form";
import type { FormField } from "../ui/form";
import { Markdown } from "../ui/Markdown";
import RichEditor from "../ui/RichEditor";
import { toast } from "../ui/toast";

/** A skill of a project or of a group. */
type AnySkill = Pick<Skill, "name" | "description"> & Partial<Skill & GroupSkill>;
type AnySkillText = AnySkill & { content: string };
interface SkillForm {
  name: string;
  description: string;
  branch?: string;
}
interface SourcesForm {
  config?: string;
  branch?: string;
}
/** Where the skills are. There is no project for those of a group. */
interface Place {
  path: string;
  base: string;
  at: string;
  name: string;
  project?: Project;
}

const POLLEN = "https://github.com/groupbees/pollen";
const example = () => `version: 2
repos:
  - repo: ${window.location.origin}/group/skills.git
    revision: main
    skills:
      - path: skills
discovery:
  - url: https://skills.example.com
`;

const sourcesField = (name: string): FormField => ({ name, label: "pollen.yaml", children: ({ onChange, ...props }) => <CodeArea {...props} className="boxed" language="yaml" rows={14} onChange={(value: string) => onChange({ target: { value } })} /> });

/** The branch of a commit: another one than the default is for a merge request. */
const branchField = (project: Project): FormField => ({ name: "branch", label: t("Target branch"), required: true, className: "mono", hint: t("The change is a commit on this branch. With the name of a new branch, you can then open a merge request."), placeholder: project.default_branch });
const afterCommit = (project: Project, at: string, branch: string | undefined, navigate: NavigateFunction, otherwise: string) =>
  navigate(branch && branch !== (project.default_branch || "main") ? `${at}/merge_requests/new?merge_request[source_branch]=${enc(branch)}` : otherwise);

function Editor({ skill, path, base, project, at, reload }: Place & { skill?: AnySkillText; reload?: () => void }) {
  const navigate = useNavigate();
  const [text, setText] = useState(skill?.content || "");
  const main = project && (project.default_branch || "main");
  const save = async ({ branch, ...form }: SkillForm) => {
    if (!text.trim()) throw new Error(t("The text of the skill is missing"));
    const body = { ...form, content: text, ...(project && { branch }) };
    const saved = await (skill ? api.put<AnySkill>(`${path}/${enc(skill.name)}`, body) : api.post<AnySkill>(path, body));
    reload?.();
    const page = `${base}/show/${enc(saved.name)}`;
    if (project) afterCommit(project, at, branch, navigate, page);
    else navigate(page);
  };
  return (
    <Card>
      <Form values={{ name: skill?.name || "", description: skill?.description || "", branch: main }} submit={skill ? t("Save changes") : t("Create skill")} onCancel={() => navigate(-1)} onSubmit={save}
        fields={[
          { name: "name", label: t("Name"), required: true, autoFocus: !skill, pattern: "[a-z0-9]+(-[a-z0-9]+)*", maxLength: 64, className: "mono", autoCapitalize: "none", hint: t("Lowercase letters, digits and hyphens, for example code-review.") },
          { name: "description", label: t("Description"), type: "textarea", rows: 2, required: true, maxLength: 1024, hint: t("What it does and when to use it: the AI agents choose a skill from this text.") },
          { name: "content", label: t("Instructions"), children: () => <RichEditor value={text} onChange={setText} label={t("Instructions")} /> },
          project && branchField(project),
        ]} />
    </Card>
  );
}

function View({ skill, path, base, project, at, name, can }: Place & { skill: AnySkillText; can: boolean }) {
  const navigate = useNavigate();
  const remove = async () => {
    await api.del(`${path}/${enc(skill.name)}`);
    navigate(base);
  };
  return (
    <>
      <PageHead title={skill.name} sub={skill.description}>
        {can && <Button to={`${base}/edit/${enc(skill.name)}`}>{t("Edit")}</Button>}
        {can && <Action confirm={project ? t("The skill {name} and the links to it are deleted from the repository.", { name: skill.name }) : t("The skill {name} is deleted. The projects which have it keep it until their skills are updated.", { name: skill.name })} done={t("Skill successfully deleted")} run={remove}>{t("Delete")}</Action>}
      </PageHead>
      {skill.error && <Alert kind="warning">{t("The AI agents can't read this skill: {error}", { error: skill.error })}</Alert>}
      <Card title={skill.path ? <Link className="mono" to={`${at}/blob/${encPath(project!.default_branch)}/${encPath(skill.path)}`}>{skill.path}</Link> : t("Instructions")} sub={<Origin skill={skill} />}>
        <Markdown text={skill.content} context={project && { project: name, projectId: project.id, ref: project.default_branch, dir: skill.path!.split("/").slice(0, -1).join("/") }} />
      </Card>
    </>
  );
}

/** The group of a source, "group acme/team" in the API. */
const groupOf = (source?: string | null) => (/^group (.+)$/.exec(source || "") || [])[1];

const Origin = ({ skill }: { skill: AnySkill }) => (skill.group ? <>{t("Group {name}", { name: skill.group })} · <Time at={skill.updated_at} /></>
  : groupOf(skill.source) ? t("From the group {name}", { name: groupOf(skill.source)! })
  : skill.source ? <>{t("Installed from {source}", { source: skill.source })}{skill.revision && <> · <span className="mono">{skill.revision.replace(/^sha256:/, "").slice(0, 8)}</span></>}</> : t("Written in this project"));

const List = ({ skills, base }: { skills: AnySkill[]; base: string }) => (
  <ul className="rows">
    {skills.map((k) => (
      <li className="row" key={k.name}>
        <div className="grow"><Link className="strong mono" to={`${base}/show/${enc(k.name)}`}>{k.name}</Link> {k.error && <Badge kind="warning">{t("Unreadable")}</Badge>}<p>{k.description}</p><p className="row-sub muted"><Origin skill={k} /></p></div>
      </li>
    ))}
  </ul>
);

const About = ({ children }: { children: ReactNode }) => <p className="muted">{children} <a href={POLLEN} target="_blank" rel="noreferrer">{t("The format of pollen.yaml")}</a></p>;

interface SourcesProps {
  project: Project;
  at: string;
  can: boolean;
  config: SkillConfig;
  reload: () => void;
}
/** Where the installed skills come from. */
function Sources({ project, at, can, config, reload }: SourcesProps) {
  const navigate = useNavigate();
  const [open, setOpen] = useState(false);
  const [changes, setChanges] = useState<SkillSync["skills"] | null>(null);
  const words = { added: t("Added"), updated: t("Updated"), unchanged: t("Unchanged"), removed: t("Removed"), kept: t("Kept, the project has its own version") };
  const sync = async (body: SourcesForm) => {
    const r = await api.post<SkillSync>(`/v1/projects/${project.id}/skills-sync`, body);
    if (!r.commit_id) toast.ok(t("The skills are already up to date"));
    setChanges(r.skills);
    setOpen(false);
    reload();
    if (r.commit_id && body.branch) afterCommit(project, at, body.branch, navigate, `${at}/skills`);
  };
  const { path, content, group_skills } = config;
  if (!can && !path) return null;
  return (
    <Card title={t("Skills from elsewhere")} sub={path ? <Link className="mono" to={`${at}/blob/${encPath(project.default_branch)}/${path}`}>{path}</Link> : undefined}
      actions={can && <>{!open && <Button small onClick={() => setOpen(true)}>{path ? t("Edit the sources") : t("Add sources")}</Button>}{(path || group_skills > 0) && !open && <Action small icon={FiRefreshCw} run={() => sync({})} done="">{t("Update the skills")}</Action>}</>}>
      {open ? (
        <Form values={{ config: content || example(), branch: project.default_branch || "main" }} submit={t("Install the skills")} onCancel={() => setOpen(false)} onSubmit={sync} quiet
          fields={[sourcesField("config"), branchField(project)]} />
      ) : (
        <About>{t("The skills of other repositories, of addresses which publish some (/.well-known/agent-skills) and of the groups of this project are copied here. An update takes their last version, and leaves the skills of the project as they are.")}</About>
      )}
      {!!changes?.length && <ul className="plain">{changes.map((c) => <li key={c.name}><span className="mono">{c.name}</span>: {words[c.status]}</li>)}</ul>}
    </Card>
  );
}

interface GroupConfigProps {
  path: string;
  can: boolean;
  config: GroupSkillConfig;
  reload: () => void;
  /** The path of the group. */
  full: string;
}

function GroupConfig({ path, can, config, reload, full }: GroupConfigProps) {
  const [open, setOpen] = useState(false);
  const inherited = config.group && config.group !== full;
  if (!can && !config.content) return null;
  return (
    <Card title={t("Skills from elsewhere")} sub={inherited ? t("From the group {name}", { name: config.group! }) : undefined}
      actions={can && !open && <><Button small onClick={() => setOpen(true)}>{config.content ? t("Edit the sources") : t("Add sources")}</Button>{config.content && !inherited && <Action small confirm={t("The new projects of the group won't get this pollen.yaml anymore.")} done={t("File successfully deleted")} run={async () => { await api.del(path); reload(); }}>{t("Delete")}</Action>}</>}>
      {open ? (
        <Form values={{ content: config.content || example() }} submit={t("Save changes")} onCancel={() => setOpen(false)} onSubmit={async (form) => { await api.put(path, form); setOpen(false); reload(); }}
          fields={[sourcesField("content")]} />
      ) : (
        <>
          <About>{t("The new projects of the group start with this pollen.yaml: the skills of other repositories, or of addresses which publish some (/.well-known/agent-skills), are installed at once.")}</About>
          {config.content && <Markdown text={`~~~~yaml\n${config.content}\n~~~~`} />}
        </>
      )}
    </Card>
  );
}

interface SkillsProps extends Place {
  group?: Group;
  can: boolean;
  rest?: string;
  intro: string;
  children?: (reload: () => void) => ReactNode;
}
/** The address, after /-/skills/: nothing, new, show/name or edit/name. */
function Skills({ path, base, at, project, group, name, can, rest = "", intro, children }: SkillsProps) {
  const [view, slug] = rest.split("/");
  const one = useApi<AnySkillText>(slug && `${path}/${enc(slug)}`);
  const list = useApi<AnySkill[]>(!rest && path, { per_page: 100 });
  const title = view === "new" ? t("New skill") : slug || t("AI skills");
  usePage([title, name], { crumbs: rest ? [[t("AI skills"), base], [title]] : [[t("AI skills")]] });
  const common = { path, base, project, at, name };
  if (view === "new") return <><PageHead title={title} />{can ? <Editor {...common} /> : <Failure error={{ status: 403 }} />}</>;
  if (slug) {
    if (one.error) return <Failure error={one.error} />;
    if (!one.data) return <Skeleton />;
    const mine = can && (!group || one.data.group === name);
    if (view === "edit") return <><PageHead title={title} />{mine ? <>{one.data.source && <Alert>{t("This skill was installed from {source}. Once changed, it belongs to the project: the updates leave it alone.", { source: groupOf(one.data.source) || one.data.source })}</Alert>}<Editor key={slug} skill={one.data} reload={one.reload} {...common} /></> : <Failure error={{ status: 403 }} />}</>;
    return <View skill={one.data} can={mine} {...common} />;
  }
  const add = can && <Button kind="confirm" icon={FiPlus} to={`${base}/new`}>{t("New skill")}</Button>;
  return (
    <>
      <PageHead title={title} sub={intro}>{add}</PageHead>
      <Card title={t("Skills")} count={list.data?.length} flush>
        <Loaded from={list} lines={3} empty={<Empty title={t("There is no skill yet")}>{t("A skill is a text which teaches a task to the AI agents: review the code your way, prepare a release, write a test…")}</Empty>}>
          {(skills) => <List skills={skills} base={base} />}
        </Loaded>
      </Card>
      {children?.(() => list.reload())}
    </>
  );
}

export function ProjectSkills({ project, scope, at, name, level, rest }: ProjectPage) {
  const config = useApi<SkillConfig>(!rest && `/v1${scope}/skills-config`);
  const can = level >= DEVELOPER && !project.archived;
  return (
    <Skills path={`/v1${scope}/skills`} base={`${at}/skills`} {...{ project, at, name, can, rest }}
      intro={t("Files of the repository, which every AI agent finds: AGENTS.md, CLAUDE.md, GEMINI.md and the others link to them. The assistant of Gitness follows them too.")}>
      {(reload) => (
        <>
          {config.data && <Sources project={project} at={at} can={can} config={config.data} reload={() => { reload(); config.reload(); }} />}
          {level >= DEVELOPER && !project.empty_repo && <p className="muted"><FiFileText aria-hidden /> <Link to={`${at}/blob/${encPath(project.default_branch || "main")}/AGENTS.md`}>AGENTS.md</Link></p>}
        </>
      )}
    </Skills>
  );
}

export function GroupSkills({ group, scope, at, name, level, rest }: GroupPage) {
  const config = useApi<GroupSkillConfig>(!rest && `/v1${scope}/skills-config`);
  const can = level >= MAINTAINER;
  return (
    <Skills path={`/v1${scope}/skills`} base={`${at}/skills`} {...{ group, at, name, can, rest }}
      intro={t("They are written in the repository of each new project of the group and of its subgroups. An older project gets them when its skills are updated.")}>
      {() => config.data && <GroupConfig path={`/v1${scope}/skills-config`} can={can} config={config.data} reload={config.reload} full={name} />}
    </Skills>
  );
}
