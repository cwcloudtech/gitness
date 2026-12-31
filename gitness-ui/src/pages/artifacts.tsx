import { useEffect, useState } from "react";
import { FiBox, FiDownload, FiPackage, FiPlus } from "react-icons/fi";
import { Link, useNavigate } from "react-router-dom";
import { t, tn } from "../i18n";
import { DEVELOPER, MAINTAINER, OWNER } from "../lib/access";
import { api } from "../lib/api";
import { bytes, dateTime } from "../lib/format";
import { usePage } from "../lib/page";
import { useApi, usePaged, useQuery } from "../lib/useApi";
import type { GroupPage, ProjectPage } from "../routes";
import type { ArtifactStore, ContainerRepository, ContainerTag, ContainerTagDetails, InfrastructureAccess, InfrastructureExisting, InfrastructureName, PackageDetails, PackageFile, Package as PackageRow } from "../types";
import { Alert, Badge, Card, Empty, Loaded, PageHead, Pager, Skeleton, Time } from "../ui/bits";
import { Action, Button, CopyField, Select } from "../ui/controls";
import type { Option } from "../ui/controls";
import { Form } from "../ui/form";
import { FilterBox } from "../ui/pickers";
import { bucketFields, existingOptions, names, refusal } from "../ui/scion-storage";

type Either = ProjectPage | GroupPage;
type Kind = "registry" | "packages" | "pages";

const types: Record<string, string> = { npm: "npm", maven: "Maven", nuget: "NuGet", pypi: "PyPI", composer: "Composer", generic: "Generic", terraform_module: "Terraform" };
const typeName = (type: string) => types[type] || type;
const settingsAt = (at: string) => `${at}/settings/packages_and_registries`;

/** What to do while there's no registry or no bucket: only who can see the setting knows it. */
export function NotReady({ page: { scope, at, level }, kind }: { page: Either; kind: Kind }) {
  const { data } = useApi<ArtifactStore>(level >= MAINTAINER && `/v1${scope}/artifacts/${kind}`);
  if (!data || (data.enabled && data.key_set)) return null;
  return (
    <Alert kind="warning">
      {data.enabled ? t("{name} has no key yet: nothing can be read or written there.", { name: data.name }) : kind === "registry" ? t("There's no container registry here yet.") : kind === "pages" ? t("There's no bucket for the websites here yet.") : t("There's no bucket for the packages here yet.")}{" "}
      {level < OWNER && t("An owner can create it.")}
      {level >= OWNER && (data.enabled ? <Button kind="confirm" small to={settingsAt(at)}>{t("Set it")}</Button> : <Button kind="confirm" small icon={FiPlus} to={settingsAt(at)}>{t("Add it")}</Button>)}
    </Alert>
  );
}

/** The packages of a project or of a group. */
export function Packages(page: Either) {
  const { scope, name } = page;
  const inGroup = "group" in page;
  const title = t("Package registry");
  usePage([title, name], { crumbs: [[title]] });
  const [query, setQuery] = useQuery();
  const search = query.get("search") || "";
  const type = query.get("type") || "";
  const list = usePaged<PackageRow[]>(`${scope}/packages`, { package_name: search, package_type: type, order_by: "created_at", sort: "desc" });
  return (
    <>
      <PageHead title={title} sub={t("Publish packages from the pipelines or from a computer, and install them with the usual tools.")} />
      <NotReady page={page} kind="packages" />
      <div className="filters">
        <FilterBox value={search} onChange={(v) => setQuery({ search: v })} />
        <Select aria-label={t("Type")} value={type} onChange={(type) => setQuery({ type })} options={[["", t("All types")], ...Object.entries(types)]} />
      </div>
      <Loaded from={list} empty={<Empty title={search || type ? t("No package matches") : t("No package yet")}>{!search && !type && t("npm, Maven, Gradle, PyPI, NuGet, Composer, Terraform modules, or any file: the documentation says how to publish each of them.")}</Empty>}>
        {(rows) => (
          <ul className="rows">
            {rows.map((p) => (
              <li className="row" key={p.id}>
                <FiPackage aria-hidden />
                <div className="grow">
                  <div className="row-title"><Link to={`/${p.project_path}/-/packages/${p.id}`}>{p.name}</Link>{p.tags.map((x) => <Badge key={x}>{x}</Badge>)}</div>
                  <div className="row-sub muted"><span className="mono">{p.version}</span><span>{typeName(p.package_type)}</span><span>{bytes(p.size)}</span>{inGroup && <Link to={`/${p.project_path}`}>{p.project_path}</Link>}{p.pipeline && <Link to={`/${p.project_path}/-/pipelines/${p.pipeline.id}`}>#{p.pipeline.id}</Link>}<Time at={p.created_at} /></div>
                </div>
              </li>
            ))}
          </ul>
        )}
      </Loaded>
      <Pager page={list.page} />
    </>
  );
}

/** The commands which install a package. A private one also needs a token: the documentation says where. */
const install = (p: PackageDetails): [label: string, command: string][] => {
  const root = `${window.location.origin}/api/v4`;
  const here = `${root}/projects/${p.project_id}/packages`;
  const v = p.version || "";
  switch (p.package_type) {
    case "npm": {
      const scope = p.name.startsWith("@") ? `${p.name.split("/")[0]}:` : "";
      return [[t("Registry"), `npm config set ${scope}registry ${here}/npm/`], [t("Installation"), `npm install ${p.name}@${v}`]];
    }
    case "maven": {
      const at = p.name.lastIndexOf("/");
      const group = p.name.slice(0, at).replaceAll("/", ".");
      return [[t("Registry"), `${here}/maven`], ["Maven", `mvn dependency:get -Dartifact=${group}:${p.name.slice(at + 1)}:${v}`], ["Gradle", `implementation("${group}:${p.name.slice(at + 1)}:${v}")`]];
    }
    case "pypi":
      return [[t("Installation"), `pip install ${p.name}==${v} --index-url ${here}/pypi/simple`]];
    case "nuget":
      return [[t("Registry"), `dotnet nuget add source ${here}/nuget/index.json --name gitness`], [t("Installation"), `dotnet add package ${p.name} --version ${v} --source gitness`]];
    case "composer":
      return [[t("Installation"), `composer require ${p.name}:${v}`]];
    case "terraform_module":
      return [[t("Module source"), `${window.location.host}/${p.project_path.split("/")[0]}/${p.name}`]];
    default:
      return [];
  }
};

/** A package: how to install it, its files and its other versions. */
export function Package({ scope, at, name, id, level }: ProjectPage) {
  const navigate = useNavigate();
  const found = useApi<PackageDetails>(`${scope}/packages/${id}`);
  const files = usePaged<PackageFile[]>(`${scope}/packages/${id}/package_files`);
  const list = `${at}/packages`;
  usePage([found.data?.name, t("Package registry"), name], { crumbs: [[t("Package registry"), list], [found.data?.name || id]] });
  const removes = level >= MAINTAINER;
  return (
    <Loaded from={found}>
      {(p) => (
        <>
          <PageHead title={<>{p.name} <small className="mono">{p.version}</small></>} sub={<>{typeName(p.package_type)} · {bytes(p.size)} · <Time at={p.created_at} />{p.tags.map((x) => <span key={x}> <Badge>{x}</Badge></span>)}</>}>
            {removes && <Action kind="danger" confirm={t("{name} and its files are deleted. Nobody can install it anymore.", { name: [p.name, p.version].filter(Boolean).join(" ") })} done={t("Package successfully deleted")} run={async () => { await api.del(`${scope}/packages/${id}`); navigate(list); }}>{t("Delete")}</Action>}
          </PageHead>
          {install(p).length > 0 && <Card title={t("Installation")}>{install(p).map(([label, command]) => <CopyField key={label} label={label} value={command} />)}</Card>}
          <Card title={t("Files")} flush>
            <Loaded from={files} empty={<Empty title={t("No file")} />}>
              {(rows) => (
                <ul className="rows">
                  {rows.map((f) => (
                    <li className="row" key={f.id}>
                      <div className="grow">
                        <div className="row-title"><strong>{f.file_name}</strong></div>
                        <div className="row-sub muted"><span>{bytes(f.size)}</span><Time at={f.created_at} />{f.file_sha256 && <span className="mono ellipsis" title={f.file_sha256}>sha256:{f.file_sha256}</span>}</div>
                      </div>
                      <div className="actions">
                        <Button small icon={FiDownload} href={`/api/v4${scope}/packages/${id}/package_files/${f.id}/download`} download>{t("Download")}</Button>
                        {removes && <Action small confirm={t("The file {name} is deleted.", { name: f.file_name })} done={t("File successfully deleted")} run={async () => { await api.del(`${scope}/packages/${id}/package_files/${f.id}`); if (rows.length === 1 && !files.page?.prev) navigate(list); else files.reload(); }}>{t("Delete")}</Action>}
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </Loaded>
          </Card>
          <Pager page={files.page} />
          {p.versions.length > 0 && (
            <Card title={t("Other versions")} count={p.versions.length} flush>
              <ul className="rows">
                {p.versions.map((v) => <li className="row" key={v.id}><div className="grow"><div className="row-title"><Link className="mono" to={`${list}/${v.id}`}>{v.version}</Link>{v.tags.map((x) => <Badge key={x}>{x}</Badge>)}</div></div><Time at={v.created_at} /></li>)}
              </ul>
            </Card>
          )}
        </>
      )}
    </Loaded>
  );
}

/** The commands which push an image and a chart, at the address of the instance. */
function PushCommands({ path }: { path: string }) {
  const host = window.location.host;
  const image = `${host}/${path.toLowerCase()}`;
  return (
    <Card title={t("Commands")} sub={t("Sign in with your username and an access token which has the scope write_registry. The jobs have all they need in $CI_REGISTRY, $CI_REGISTRY_USER and $CI_REGISTRY_PASSWORD.")}>
      <CopyField label="Docker" value={`docker login ${host}`} />
      <CopyField value={`docker build -t ${image} .`} />
      <CopyField value={`docker push ${image}`} />
      <CopyField label="Helm" value={`helm push chart-1.0.0.tgz oci://${image}`} />
    </Card>
  );
}

/** The images and the charts of a project or of a group. */
export function Images(page: Either) {
  const { scope, name } = page;
  const inGroup = "group" in page;
  const title = t("Container registry");
  usePage([title, name], { crumbs: [[title]] });
  const [query, setQuery] = useQuery();
  const search = query.get("search") || "";
  const list = usePaged<ContainerRepository[]>(`${scope}/registry/repositories`, { search, tags_count: true });
  return (
    <>
      <PageHead title={title} sub={t("The Docker images, the Helm charts and the other OCI artifacts.")} />
      <NotReady page={page} kind="registry" />
      <div className="filters"><FilterBox value={search} onChange={(v) => setQuery({ search: v })} /></div>
      <Loaded from={list} empty={<Empty title={search ? t("No image matches") : t("No image yet")} />}>
        {(rows) => (
          <ul className="rows">
            {rows.map((x) => (
              <li className="row" key={x.id}>
                <FiBox aria-hidden />
                <div className="grow">
                  <div className="row-title"><Link to={`/${x.project_path}/-/container_registry/${x.id}`}>{inGroup ? x.path : x.name || x.path}</Link></div>
                  <div className="row-sub muted"><span className="mono">{x.location}</span>{x.tags_count != null && <span>{tn(x.tags_count, "{n} tag", "{n} tags")}</span>}<Time at={x.updated_at} /></div>
                </div>
              </li>
            ))}
          </ul>
        )}
      </Loaded>
      <Pager page={list.page} />
      {!inGroup && <PushCommands path={name} />}
    </>
  );
}

/** A tag: its size and its date are read when it's shown. */
function TagRow({ path, tag, removes, reload }: { path: string; tag: ContainerTag; removes: boolean; reload: () => void }) {
  const { data, error } = useApi<ContainerTagDetails>(`${path}/tags/${encodeURIComponent(tag.name)}`);
  const chart = data?.kind === "helm";
  const at = tag.location.lastIndexOf(":");
  return (
    <li className="row">
      <div className="grow">
        <div className="row-title"><strong className="mono">{tag.name}</strong>{chart && <Badge kind="info">Helm</Badge>}{data?.platforms.map((x) => <Badge key={x}>{x}</Badge>)}</div>
        {error ? <div className="row-sub muted">{t("Its details can't be read.")}</div> : !data ? <Skeleton lines={1} /> : (
          <div className="row-sub muted"><span>{bytes(data.total_size)}</span><span className="mono ellipsis" title={data.digest}>{data.digest.slice(0, 19)}</span>{data.created_at && <span title={dateTime(data.created_at)}><Time at={data.created_at} /></span>}</div>
        )}
        {data && <CopyField value={chart ? `helm pull oci://${tag.location.slice(0, at)} --version ${tag.name.replaceAll("_", "+")}` : `docker pull ${tag.location}`} />}
      </div>
      {removes && <Action small confirm={t("The tag {name} is deleted. The other tags of the same image stay.", { name: tag.name })} done={t("Tag successfully deleted")} run={async () => { await api.del(`${path}/tags/${encodeURIComponent(tag.name)}`); reload(); }}>{t("Delete")}</Action>}
    </li>
  );
}

/** An image or a chart, with its tags. */
export function Image({ scope, at, name, id, level }: ProjectPage) {
  const navigate = useNavigate();
  const path = `${scope}/registry/repositories/${id}`;
  const list = `${at}/container_registry`;
  const found = useApi<ContainerRepository>(path);
  const tags = usePaged<ContainerTag[]>(`${path}/tags`);
  const title = found.data && (found.data.name || found.data.path);
  usePage([title, t("Container registry"), name], { crumbs: [[t("Container registry"), list], [title || id]] });
  const removes = level >= DEVELOPER;
  return (
    <Loaded from={found}>
      {(x) => (
        <>
          <PageHead title={title} sub={<span className="mono">{x.location}</span>}>
            {removes && <Action kind="danger" confirm={t("{name} is deleted with all its tags. Nobody can pull it anymore.", { name: x.path })} done={t("Image successfully deleted")} run={async () => { await api.del(path); navigate(list); }}>{t("Delete")}</Action>}
          </PageHead>
          <Card title={t("Tags")} count={x.tags_count} flush>
            <Loaded from={tags} empty={<Empty title={t("No tag left")} />}>
              {(rows) => <ul className="rows">{rows.map((tag) => <TagRow key={tag.name} path={path} tag={tag} removes={removes} reload={() => { tags.reload(); found.reload(); }} />)}</ul>}
            </Loaded>
          </Card>
          <Pager page={tags.page} />
        </>
      )}
    </Loaded>
  );
}

type NewStore = Partial<Record<"cloud" | "region" | "existing" | "endpoint" | "bucket" | "folder" | "access_key" | "secret_key", string>> & { in_bucket?: boolean };
interface StoreForm extends NewStore {
  source: string;
}
interface Key {
  access_key: string;
  secret_key: string;
}

/** The form of a new store: a bucket whose settings are given, or one which the infrastructure provider creates. An administrator may import one instead. */
function Creation({ infra, kind, create }: { infra: InfrastructureAccess; kind: Kind; create: (form: NewStore) => Promise<void> }) {
  const [cloud, setCloud] = useState("");
  const [source, setSource] = useState(infra.configured ? "new" : "bucket");
  const creates = source === "new";
  const [inBucket, setInBucket] = useState(false);
  const registry = kind === "registry";
  const what = registry && !(creates && inBucket) ? "registry" : "bucket";
  const imports = source === "existing";
  const existing = useApi<InfrastructureExisting[]>(imports && `/v1/infrastructure/existing?kind=${what}`);
  const clouds = useApi<InfrastructureName[]>(creates && infra.clouds && `/v1/infrastructure/clouds?kind=${what}`);
  const ready = !infra.clouds || cloud;
  const regions = useApi<InfrastructureName[]>(creates && ready && `/v1/infrastructure/regions?kind=${what}&cloud=${encodeURIComponent(cloud)}`);
  const only = (l?: InfrastructureName[]) => (l?.length === 1 ? l[0].name : "");
  const single = only(clouds.data);
  useEffect(() => { if (single) setCloud(single); }, [single]);
  const region = (ready && only(regions.data)) || "";
  return (
    <Form<StoreForm> key={`${source}-${inBucket}-${cloud}-${region}`} onSubmit={({ source: from, existing, ...form }) => create(from === "existing" ? { existing } : form)} submit={imports ? t("Import") : creates ? t("Create") : undefined} values={{ source, ...(creates && { cloud, region, ...(registry && { in_bucket: inBucket }) }) }}
      done={imports ? (registry ? t("Container registry successfully imported") : t("Bucket successfully imported")) : !creates ? t("Storage successfully saved") : registry ? t("Container registry successfully created") : t("Bucket successfully created")}
      fields={[
        infra.configured && { name: "source", label: registry ? t("Container registry") : t("Bucket"), type: "radio", onChange: setSource, options: [["new", t("Create a new one"), t("{name} creates it, with a key of its own.", { name: infra.name! })], ["bucket", t("Give the settings of a bucket"), t("A bucket of AWS, Scaleway, OVHcloud, SeaweedFS, MinIO…")], ...(infra.imports ? [["existing", t("Import an existing one"), t("{name} already has it, and no group or project uses it.", { name: infra.name! })] as Option] : [])] },
        imports && { name: "existing", label: t("Name"), type: "select", search: true, required: true, options: existingOptions(registry ? t("Select a container registry") : t("Select a bucket"), existing.error ? [] : existing.data), hint: existing.error?.message ?? (existing.data?.length === 0 && t("There's nothing left to import.")) },
        ...(source === "bucket" ? bucketFields() : []),
        creates && registry && { name: "in_bucket", label: t("Create the registry in a bucket"), type: "switch", hint: t("A bucket is created in place of a container registry, which may cost more, and Gitness is the registry. Without it, this is only done when the provider has no registries."), onChange: (on) => { setInBucket(on); setCloud(""); } },
        creates && infra.clouds && { name: "cloud", label: t("Provider"), type: "select", search: true, required: true, options: names(t("Select a provider"), clouds.error ? [] : clouds.data), hint: clouds.error?.message, onChange: setCloud },
        creates && { name: "region", label: t("Region"), type: "select", search: true, required: true, disabled: !ready, options: names(t("Select a region"), !ready || regions.error ? [] : regions.data), hint: regions.error?.message },
      ]}>
      {source !== "bucket" && <p className="muted">{imports ? t("Gitness uses it with the key it already has. What is inside stays there, and isn't shown.") : t("{name} creates it, with a key of its own. It has the name of the project or of the group, with a few characters which make it unique. The creation may take a few minutes: stay on this page.", { name: infra.name! })}</p>}
    </Form>
  );
}

/** Where the images or the packages are: the store is created, gets another key, or is forgotten. */
function Store({ scope, level, kind }: { scope: string; level: number; kind: Kind }) {
  const path = `/v1${scope}/artifacts/${kind}`;
  const store = useApi<ArtifactStore>(path);
  const { data: infra } = useApi<InfrastructureAccess>("/v1/infrastructure");
  const [typing, setTyping] = useState(false);
  const registry = kind === "registry";
  const owns = level >= OWNER;
  /** The setting may have changed even when the answer is an error: the store exists, but its key doesn't work yet. */
  const change = async (call: () => Promise<ArtifactStore>, forbidden: string, unsupported: string) => {
    try {
      store.setData(await call());
      setTyping(false);
    } catch (e) {
      store.reload();
      throw refusal(e, forbidden, unsupported);
    }
  };
  const create = (form: NewStore) => change(() => api.post<ArtifactStore>(path, form), registry ? t("You don't have the right to create a container registry on the infrastructure") : t("You don't have the right to create a bucket on the infrastructure"),
    registry && !form.in_bucket ? t("This provider implements neither the container registries nor the buckets: choose another one") : t("This provider doesn't implement the creation of a bucket: choose another one"));
  return (
    <Card title={registry ? t("Container registry") : kind === "pages" ? "Pages" : t("Package registry")} sub={kind === "pages" ? t("The websites which the jobs publish are in a bucket, and Gitness serves them.") : registry ? t("The Docker images, the Helm charts and the other OCI artifacts are in a registry of the infrastructure provider, or in a bucket.") : t("The files of the packages are in a bucket.")}>
      <Loaded from={store} lines={3}>
        {(s) => (
          <>
            {s.enabled && !s.own && <p>{t("Inherited from {group}: {place}", { group: s.inherited_from!, place: `${s.name} (${s.region})` })}</p>}
            {s.own && (
              <>
                <dl className="facts">
                  <dt>{t("Name")}</dt><dd className="mono">{s.name}</dd>
                  {s.provider && <><dt>{t("Provider")}</dt><dd>{[s.provider, s.cloud].filter(Boolean).join(" · ")}</dd></>}
                  {s.folder && <><dt>{t("Folder")}</dt><dd className="mono">{s.folder}</dd></>}
                  <dt>{t("Region")}</dt><dd>{s.region}</dd>
                  <dt>{t("Address")}</dt><dd className="mono">{s.endpoint}</dd>
                  {s.access_key && <><dt>{t("Access key")}</dt><dd className="mono">{s.access_key}</dd></>}
                </dl>
                {s.on_bucket && <p className="muted">{t("The images are in this bucket, and Gitness is their registry.")}</p>}
                {!s.key_set && <Alert kind="warning">{t("{name} gave no key for {store}. Give one which can read, write and delete there: it's in the console of the provider.", { name: s.provider, store: s.name })}</Alert>}
                {owns && (typing || !s.key_set) && (
                  <Form<Key> onCancel={s.key_set ? () => setTyping(false) : undefined} done={t("Credentials successfully saved")} values={{ access_key: s.access_key || "", secret_key: "" }}
                    onSubmit={async (form) => { store.setData(await api.put<ArtifactStore>(path, form)); setTyping(false); }}
                    fields={[
                      { name: "access_key", label: registry && !s.on_bucket ? t("User of the registry") : t("Access key"), required: true, autoComplete: "off", dir: "ltr" },
                      { name: "secret_key", label: registry && !s.on_bucket ? t("Password of the registry") : t("Secret key"), type: "password", required: true, autoComplete: "new-password", dir: "ltr" },
                    ]} />
                )}
                {owns && !typing && (
                  <div className="actions">
                    {infra?.configured && (
                      <Action small confirm={t("{name} gives a new key to {store}, and Gitness keeps it. The current one stops working at once, wherever else it's used.", { name: infra.name!, store: s.name })} done={t("Credentials successfully renewed")}
                        run={() => change(() => api.post<ArtifactStore>(`${path}/key`), t("You don't have the right to renew these credentials on the infrastructure"), t("This provider doesn't implement the renewal of the credentials: replace them by hand"))}>{t("Refresh the credentials")}</Action>
                    )}
                    {s.key_set && <Button small onClick={() => setTyping(true)}>{t("Replace the credentials")}</Button>}
                    {!s.used && <Action small confirm={t("Gitness forgets {store}. It stays at the provider, where you can delete it.", { store: s.name })} done={t("Successfully removed")} run={async () => store.setData(await api.del<ArtifactStore>(path))}>{t("Remove")}</Action>}
                  </div>
                )}
              </>
            )}
            {!s.own && (owns ? infra && <Creation infra={infra} kind={kind} create={create} /> : !s.enabled && <p>{t("An owner can create it.")}</p>)}
          </>
        )}
      </Loaded>
    </Card>
  );
}

/** Settings > Packages and registries, of a project or of a group. */
export function ArtifactSettings(page: Either) {
  const title = t("Packages and registries");
  usePage([title, page.name], { crumbs: [[t("Settings")], [title]] });
  return (
    <>
      <PageHead title={title} sub={"group" in page ? t("The projects and the subgroups without their own follow these ones.") : t("Without its own, the project follows the ones of its group.")} />
      <Store scope={page.scope} level={page.level} kind="registry" />
      <Store scope={page.scope} level={page.level} kind="packages" />
      <Store scope={page.scope} level={page.level} kind="pages" />
    </>
  );
}
