import { useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { t } from "../i18n";
import { ownsProjects } from "../lib/access";
import type { Me } from "../lib/access";
import { api } from "../lib/api";
import { slug } from "../lib/format";
import { usePage } from "../lib/page";
import { useUser } from "../lib/session";
import { useApi } from "../lib/useApi";
import type { ProjectPage } from "../routes";
import type { Group, Namespace, Project } from "../types";
import { Alert, Card, Empty, PageHead, Skeleton } from "../ui/bits";
import { Tabs } from "../ui/controls";
import type { Option } from "../ui/controls";
import { Form, repositoryOptions, visibilityOptions } from "../ui/form";
import { storageOptions, useBucket, where } from "../ui/scion-storage";
import type { BucketBody, BucketForm, StorageSetting } from "../ui/scion-storage";
import { toast } from "../ui/toast";

interface ProjectForm extends BucketForm {
  name: string;
  path: string;
  namespace_id: number;
  description?: string;
  visibility: string;
  repository_type: string;
  storage: string;
  initialize_with_readme: boolean;
  import_url?: string;
  skills: boolean;
  scion_storage?: { type: "disk" } | BucketBody;
}

interface GroupForm {
  name: string;
  path: string;
  description?: string;
  visibility: string;
}

/** Follows the name in the path until the path is typed. */
const withPath = (name: string, set: (name: string, value: unknown) => void, form: { name?: string; path?: string }) => (!form.path || form.path === slug(form.name || "")) && set("path", slug(name));

/** The namespaces for a new project: an external reporter has none in their own. */
const usable = (spaces: Namespace[] | undefined, user: Me) => (spaces || []).filter((n) => n.kind === "group" || ownsProjects(user));
const NoRoom = () => <Empty title={t("You can't create projects")}>{t("Your account opens issues on the public projects. Ask an administrator for more rights.")}</Empty>;

export function NewProject() {
  usePage(t("New project"), { crumbs: [[t("Projects"), "/dashboard/projects"], [t("New project")]] });
  const navigate = useNavigate();
  const [query] = useSearchParams();
  const user = useUser()!;
  const [mode, setMode] = useState("blank");
  const [picked, setPicked] = useState<number>();
  const [scion, setScion] = useState(false);
  const spaces = useApi<Namespace[]>("/namespaces", { per_page: 100 });
  const wanted = Number(query.get("namespace_id"));
  const list = usable(spaces.data, user);
  const first = list.find((n) => n.id === wanted) || list.find((n) => n.id === user.namespace_id) || list[0];
  const space = list.find((n) => n.id === picked) || first;
  // Only the owners of a group choose where its scion repositories are kept: this refuses the others.
  const group = useApi<StorageSetting>(scion && space?.kind === "group" ? `/groups/${space.id}/scion_storage` : null);
  const chooses = scion && (space?.kind !== "group" || !!group.data);
  const own = useBucket(chooses);
  const storages: Option[] = storageOptions().slice(1);
  if (space?.kind === "group") storages.unshift(["inherited", t("Inherit from the parent group"), group.data && t("Now: {place}", { place: where(group.data) })]);
  if (spaces.loading) return <Skeleton />;
  if (!list.length) return <NoRoom />;
  const usual = (n?: Namespace) => (n?.kind === "group" ? "inherited" : "disk");
  const change = (to: string) => { setMode(to); setPicked(undefined); setScion(false); };
  const create = async ({ initialize_with_readme, import_url, skills, storage, endpoint, region, bucket, folder, access_key, secret_key, create_bucket, import_bucket, existing, new_cloud, new_region, new_access_key, new_secret_key, ...form }: ProjectForm) => {
    if (chooses && storage === "disk") form.scion_storage = { type: "disk" };
    const post = (scion_storage = form.scion_storage) => api.post<Project & { skills_error?: string }>("/projects", { ...form, scion_storage, namespace_id: Number(form.namespace_id), skills: skills && (mode === "import" || initialize_with_readme), ...(mode === "import" ? { import_url } : { initialize_with_readme }) });
    const p = chooses && storage === "s3"
      ? await own.send({ endpoint, region, bucket, folder, access_key, secret_key, create_bucket, import_bucket, existing, new_cloud, new_region, new_access_key, new_secret_key }, post)
      : await post();
    if (p.skills_error) toast.error(new Error(p.skills_error));
    navigate(`/${p.path_with_namespace}`);
  };
  return (
    <>
      <PageHead title={t("New project")} sub={t("A project holds a repository, its issues, its merge requests and its pipelines.")} />
      <Tabs label={t("New project")} items={[["blank", t("Create blank project")], ["import", t("Import a repository by URL")]].map(([k, label]) => ({ label, active: mode === k, onClick: () => mode !== k && change(k) }))} />
      <Card>
        <Form key={mode} submit={t("Create project")} onSubmit={create} onCancel={() => navigate(-1)} values={{ namespace_id: first?.id, visibility: "private", repository_type: "git", storage: usual(first), initialize_with_readme: true, skills: true }}
          fields={(form) => [
            mode === "import" && { name: "import_url", label: t("Git repository URL"), type: "url", required: true, placeholder: "https://example.com/group/project.git", hint: t("Its branches, its tags and its commits are copied.") },
            { name: "name", label: t("Project name"), required: true, autoFocus: true, onChange: withPath },
            { name: "namespace_id", label: t("Group or namespace"), type: "select", required: true, options: list.map((n) => [n.id, n.full_path]), onChange: (v, set) => { setPicked(Number(v)); set("storage", usual(list.find((n) => n.id === Number(v)))); } },
            { name: "path", label: t("Project slug"), required: true, pattern: "[a-zA-Z0-9_][a-zA-Z0-9_.\\-]*", autoCapitalize: "none" },
            { name: "description", label: t("Description"), type: "textarea", rows: 2 },
            { name: "visibility", label: t("Visibility level"), type: "radio", options: visibilityOptions() },
            { name: "repository_type", label: t("Repository type"), type: "radio", options: repositoryOptions(), hint: t("An owner can change it later, in the settings."), onChange: (v) => setScion(v === "scion") },
            ...(chooses ? [
              { name: "storage", label: t("Storage"), type: "radio", options: storages },
              ...(form.storage === "s3" ? own.fields(form) : []),
            ] : []),
            mode === "blank" && { name: "initialize_with_readme", label: t("Initialize repository with a README"), type: "checkbox", hint: form.repository_type === "scion" ? t("The project begins with a first changeset.") : t("The project can be cloned right away. Leave it out to push an existing repository.") },
            (mode === "import" || form.initialize_with_readme) && list.find((n) => n.id === Number(form.namespace_id))?.kind === "group" && { name: "skills", label: t("Add the AI skills of the group"), type: "checkbox", hint: t("They are written in the repository, with AGENTS.md, CLAUDE.md and the other files which the AI agents read. Nothing is added when the group has none.") },
          ]} />
      </Card>
    </>
  );
}

export function NewGroup() {
  const [query] = useSearchParams();
  const parentId = query.get("parent_id");
  const parent = useApi<Group>(parentId && `/groups/${parentId}`, { with_projects: false });
  const title = parentId ? t("New subgroup") : t("New group");
  usePage(title, { crumbs: [[t("Groups"), "/dashboard/groups"], [title]] });
  const navigate = useNavigate();
  if (parent.loading) return <Skeleton />;
  const create = async (form: GroupForm) => navigate(`/groups/${(await api.post<Group>("/groups", { ...form, parent_id: parentId ? Number(parentId) : undefined })).full_path}`);
  return (
    <>
      <PageHead title={title} sub={t("A group brings projects and people together.")} />
      <Card>
        {parent.data && <Alert>{t("It will be created in {name}.", { name: parent.data.full_path })}</Alert>}
        <Form submit={title} onSubmit={create} onCancel={() => navigate(-1)} values={{ visibility: parent.data?.visibility || "private" }}
          fields={[
            { name: "name", label: t("Group name"), required: true, autoFocus: true, onChange: withPath },
            { name: "path", label: t("Group URL"), required: true, pattern: "[a-zA-Z0-9_][a-zA-Z0-9_.\\-]*", autoCapitalize: "none", hint: `${window.location.origin}/${parent.data ? `${parent.data.full_path}/` : ""}…` },
            { name: "description", label: t("Description"), type: "textarea", rows: 2 },
            { name: "visibility", label: t("Visibility level"), type: "radio", options: visibilityOptions() },
          ]} />
      </Card>
    </>
  );
}

export function Fork({ project, scope, name }: ProjectPage) {
  const user = useUser();
  usePage([t("Fork project"), name], { crumbs: [[t("Fork project")]] });
  const navigate = useNavigate();
  const spaces = useApi<Namespace[]>("/namespaces", { per_page: 100 });
  if (spaces.loading) return <Skeleton />;
  const list = usable(spaces.data, user).filter((n) => n.id !== project.namespace.id);
  if (!list.length && !ownsProjects(user)) return <NoRoom />;
  return (
    <>
      <PageHead title={t("Fork project")} sub={t("A fork is a copy: you change it without touching the original, then propose your changes with a merge request.")} />
      <Card>
        <Form submit={t("Fork project")} onSubmit={async (form) => navigate(`/${(await api.post<Project>(`${scope}/fork`, { ...form, namespace_id: Number(form.namespace_id) })).path_with_namespace}`)} onCancel={() => navigate(-1)}
          values={{ name: project.name, path: project.path, namespace_id: list[0]?.id, visibility: project.visibility }}
          fields={[
            { name: "name", label: t("Project name"), required: true },
            { name: "namespace_id", label: t("Group or namespace"), type: "select", required: true, options: list.map((n) => [n.id, n.full_path]) },
            { name: "path", label: t("Project slug"), required: true },
            { name: "visibility", label: t("Visibility level"), type: "radio", options: visibilityOptions() },
          ]} />
      </Card>
    </>
  );
}
