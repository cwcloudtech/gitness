import { useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { t } from "../i18n";
import { api } from "../lib/api";
import { slug } from "../lib/format";
import { usePage } from "../lib/page";
import { useUser } from "../lib/session";
import { useApi } from "../lib/useApi";
import { Alert, Card, PageHead, Skeleton } from "../ui/bits";
import { Tabs } from "../ui/controls";
import { Form, visibilityOptions } from "../ui/form";

/** Follows the name in the path until the path is typed. */
const withPath = (name, set, form) => (!form.path || form.path === slug(form.name || "")) && set("path", slug(name));

export function NewProject() {
  usePage(t("New project"), { crumbs: [[t("Projects"), "/dashboard/projects"], [t("New project")]] });
  const navigate = useNavigate();
  const [query] = useSearchParams();
  const user = useUser();
  const [mode, setMode] = useState("blank");
  const spaces = useApi("/namespaces", { per_page: 100 });
  if (spaces.loading) return <Skeleton />;
  const wanted = Number(query.get("namespace_id"));
  const list = spaces.data || [];
  const first = list.find((n) => n.id === wanted) || list.find((n) => n.id === user.namespace_id) || list[0];
  const create = async ({ initialize_with_readme, import_url, ...form }) => {
    const p = await api.post("/projects", { ...form, namespace_id: Number(form.namespace_id), ...(mode === "import" ? { import_url } : { initialize_with_readme }) });
    navigate(`/${p.path_with_namespace}`);
  };
  return (
    <>
      <PageHead title={t("New project")} sub={t("A project holds a repository, its issues, its merge requests and its pipelines.")} />
      <Tabs label={t("New project")} items={[["blank", t("Create blank project")], ["import", t("Import a repository by URL")]].map(([k, label]) => ({ label, active: mode === k, onClick: () => setMode(k) }))} />
      <Card>
        <Form key={mode} submit={t("Create project")} onSubmit={create} onCancel={() => navigate(-1)} values={{ namespace_id: first?.id, visibility: "private", initialize_with_readme: true }}
          fields={[
            mode === "import" && { name: "import_url", label: t("Git repository URL"), type: "url", required: true, placeholder: "https://example.com/group/project.git", hint: t("Its branches, its tags and its commits are copied.") },
            { name: "name", label: t("Project name"), required: true, autoFocus: true, onChange: withPath },
            { name: "namespace_id", label: t("Group or namespace"), type: "select", required: true, options: list.map((n) => [n.id, n.full_path]) },
            { name: "path", label: t("Project slug"), required: true, pattern: "[a-zA-Z0-9_][a-zA-Z0-9_.\\-]*", autoCapitalize: "none" },
            { name: "description", label: t("Description"), type: "textarea", rows: 2 },
            { name: "visibility", label: t("Visibility level"), type: "radio", options: visibilityOptions() },
            mode === "blank" && { name: "initialize_with_readme", label: t("Initialize repository with a README"), type: "checkbox", hint: t("The project can be cloned right away. Leave it out to push an existing repository.") },
          ]} />
      </Card>
    </>
  );
}

export function NewGroup() {
  const [query] = useSearchParams();
  const parentId = query.get("parent_id");
  const parent = useApi(parentId && `/groups/${parentId}`, { with_projects: false });
  const title = parentId ? t("New subgroup") : t("New group");
  usePage(title, { crumbs: [[t("Groups"), "/dashboard/groups"], [title]] });
  const navigate = useNavigate();
  if (parent.loading) return <Skeleton />;
  const create = async (form) => navigate(`/groups/${(await api.post("/groups", { ...form, parent_id: parentId ? Number(parentId) : undefined })).full_path}`);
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

export function Fork({ project, scope, name }) {
  usePage([t("Fork project"), name], { crumbs: [[t("Fork project")]] });
  const navigate = useNavigate();
  const spaces = useApi("/namespaces", { per_page: 100 });
  if (spaces.loading) return <Skeleton />;
  const list = (spaces.data || []).filter((n) => n.id !== project.namespace.id);
  return (
    <>
      <PageHead title={t("Fork project")} sub={t("A fork is a copy: you change it without touching the original, then propose your changes with a merge request.")} />
      <Card>
        <Form submit={t("Fork project")} onSubmit={async (form) => navigate(`/${(await api.post(`${scope}/fork`, { ...form, namespace_id: Number(form.namespace_id) })).path_with_namespace}`)} onCancel={() => navigate(-1)}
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
