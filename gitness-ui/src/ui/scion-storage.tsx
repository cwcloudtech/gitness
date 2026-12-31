import { useEffect, useRef, useState } from "react";
import { t } from "../i18n";
import { ApiError, api } from "../lib/api";
import { bytes } from "../lib/format";
import { useApi } from "../lib/useApi";
import type { InfrastructureAccess, InfrastructureExisting, InfrastructureName } from "../types";
import { Alert, Badge, Card, Failure } from "./bits";
import { Action } from "./controls";
import type { Option } from "./controls";
import { Form } from "./form";
import type { FormField } from "./form";
import { toast } from "./toast";

interface Disk {
  type: "disk";
  bucket?: undefined;
}
interface Bucket {
  type: "s3";
  endpoint: string;
  region: string;
  bucket: string;
  folder: string;
  path_style: string;
}
/** Where scion repositories are kept. */
export type Place = Disk | Bucket;
/** The setting of a project or of a group: its own, or the one it inherits. */
export type StorageSetting = Place & {
  own: boolean;
  inherited_from: string | null;
  /** Only with its own bucket. */
  access_key?: string;
  moving: number;
  /** Of a project only. */
  current?: (Place & { packs: number; packs_size: number; journal_rows: number; journal_size: number }) | null;
  status?: "none" | "running" | "success" | "failed";
  error?: string | null;
  settled?: boolean;
};
/** The fields of a bucket: an existing one, or one that the infrastructure provider creates. */
export interface BucketForm {
  endpoint?: string;
  region?: string;
  bucket?: string;
  folder?: string;
  path_style?: string;
  access_key?: string;
  secret_key?: string;
  create_bucket?: boolean;
  import_bucket?: boolean;
  existing?: string;
  new_cloud?: string;
  new_region?: string;
  new_access_key?: string;
  new_secret_key?: string;
}
/** A bucket that the provider created without giving a key for it. */
interface Keyless {
  by: string;
  endpoint: string;
  region: string;
  bucket: string;
}
interface StorageForm extends BucketForm {
  mode: string;
}

export const where = (s?: Place | null) => (s?.type === "s3" ? [s.bucket, s.folder].filter(Boolean).join("/") + ` (${s.endpoint.replace(/^https?:\/\//, "")})` : t("Disk of the instance"));

export const storageOptions = (): Option[] => [
  ["inherited", t("Inherited"), t("The one of the closest group which has chosen, or else the disk of the instance.")],
  ["disk", t("Disk of the instance"), t("With several instances, they must share it.")],
  ["s3", t("Object storage (S3)"), t("A bucket of AWS, Scaleway, OVHcloud, SeaweedFS, MinIO…")],
];

/** The settings of a bucket. own: its secret key is already there, for this address and this access key. */
export const bucketFields = (own?: boolean): FormField[] => [
  { name: "endpoint", label: t("Address of the storage"), placeholder: "https://s3.fr-par.scw.cloud", dir: "ltr", hint: t("Empty for AWS.") },
  { name: "region", label: t("Region"), placeholder: "us-east-1", dir: "ltr" },
  { name: "bucket", label: t("Bucket"), required: true, dir: "ltr" },
  { name: "folder", label: t("Folder"), dir: "ltr", hint: t("Optional, when the bucket has something else.") },
  { name: "access_key", label: t("Access key"), required: true, autoComplete: "off", dir: "ltr" },
  { name: "secret_key", label: t("Secret key"), type: "password", required: !own, autoComplete: "new-password", dir: "ltr", hint: own && t("Leave it empty to keep the current one.") },
];

/** What the API reads of these fields. keyless: the bucket is already there, and only misses its key. */
const bucketBody = ({ create_bucket, import_bucket, existing, new_cloud, new_region, new_access_key, new_secret_key, endpoint, region, bucket, folder, path_style, access_key, secret_key }: BucketForm, keyless?: Keyless) => {
  if ((create_bucket || import_bucket) && keyless) return { type: "s3", endpoint: keyless.endpoint, region: keyless.region, bucket: keyless.bucket, access_key: new_access_key, secret_key: new_secret_key };
  if (import_bucket) return { type: "s3", existing };
  if (create_bucket) return { type: "s3", create_bucket, cloud: new_cloud, region: new_region };
  return { type: "s3", endpoint, region, bucket, folder, path_style, access_key, ...(secret_key && { secret_key }) };
};
export type BucketBody = ReturnType<typeof bucketBody>;

export const names = (choose: string, l?: InfrastructureName[]): Option[] => [["", l ? choose : t("Loading…")], ...(l || []).map(({ name }): Option => [name, name])];

/** What the infrastructure provider already has, and which can be imported. */
export const existingOptions = (choose: string, l?: InfrastructureExisting[]): Option[] => [["", l ? choose : t("Loading…")], ...(l || []).map((x): Option => [x.id, `${x.name} (${[x.cloud, x.region].filter(Boolean).join(" · ")})`])];

/** An error of the infrastructure provider, in the language of the reader when it has refused for want of rights, or doesn't implement what is asked. */
export const refusal = (e: unknown, forbidden: string, unsupported: string) => {
  if (!(e instanceof ApiError)) return e;
  const text = { infrastructure_forbidden: forbidden, infrastructure_unsupported: unsupported }[String(e.data?.code)];
  return text ? new ApiError(text, e.status, e.data, e.cid) : e;
};

/**
 * The fields of a bucket, with a switch to have it created when the instance has an infrastructure provider,
 * and send, which gives the API what they say: when the bucket is created without a key, the fields then ask for one.
 * shown: whether the object storage is chosen, or may be.
 */
export function useBucket(shown: boolean) {
  const [creates, setCreates] = useState(false);
  const [imports, setImports] = useState(false);
  const [cloud, setCloud] = useState("");
  const [keyless, setKeyless] = useState<Keyless>();
  const { data: infra } = useApi<InfrastructureAccess>(shown && "/v1/infrastructure");
  const clouds = useApi<InfrastructureName[]>(creates && infra?.clouds && "/v1/infrastructure/clouds");
  const regions = useApi<InfrastructureName[]>(creates && (!infra?.clouds || cloud) && `/v1/infrastructure/regions?cloud=${encodeURIComponent(cloud)}`);
  const existing = useApi<InfrastructureExisting[]>(imports && "/v1/infrastructure/existing");
  const send = async <T,>(form: BucketForm, call: (body: BucketBody) => Promise<T>) => {
    try {
      const value = await call(bucketBody(form, keyless));
      setKeyless(undefined);
      return value;
    } catch (e) {
      if (e instanceof ApiError && e.data?.code === "bucket_without_key") setKeyless({ by: String(e.data.provider), endpoint: String(e.data.endpoint), region: String(e.data.region), bucket: String(e.data.bucket) });
      throw refusal(e, t("You don't have the right to create a bucket on the infrastructure"), t("This provider doesn't implement the creation of a bucket: choose another one"));
    }
  };
  const fields = (form: BucketForm, own?: boolean): (FormField<BucketForm> | false)[] => {
    if (!infra?.configured) return bucketFields(own);
    const name = infra.name!;
    const create: FormField<BucketForm> = { name: "create_bucket", label: t("Create the bucket"), type: "switch", onChange: (on, set) => { setCreates(on); setImports(false); set("import_bucket", false); setKeyless(undefined); }, hint: form.create_bucket && !keyless ? t("{name} creates it, with a key of its own. It has the name of the project or of the group, with a few characters which make it unique. The creation may take a few minutes: stay on this page.", { name }) : t("{name} creates it, with a key of its own.", { name }) };
    const take: FormField<BucketForm> | false = infra.imports && { name: "import_bucket", label: t("Import an existing bucket"), type: "switch", onChange: (on, set) => { setImports(on); setCreates(false); set("create_bucket", false); setKeyless(undefined); }, hint: t("{name} already has it, and no group or project uses it.", { name }) };
    if (!form.create_bucket && !form.import_bucket) return [create, take, ...bucketFields(own)];
    if (keyless) {
      return [
        create,
        take,
        { name: "keyless", render: () => <Alert kind="warning">{t("{name} gave no key for the bucket {bucket}. Give one which can read, write and delete there: it's in the console of the provider.", { name: keyless.by, bucket: keyless.bucket })}</Alert> },
        { name: "new_access_key", label: t("Access key"), required: true, autoComplete: "off", dir: "ltr" },
        { name: "new_secret_key", label: t("Secret key"), type: "password", required: true, autoComplete: "new-password", dir: "ltr" },
      ];
    }
    if (form.import_bucket) {
      return [
        create,
        take,
        { name: "existing", label: t("Bucket"), type: "select", search: true, required: true, options: existingOptions(t("Select a bucket"), existing.error ? [] : existing.data), hint: existing.error?.message ?? (existing.data?.length === 0 && t("There's nothing left to import.")) },
      ];
    }
    return [
      create,
      take,
      infra.clouds && { name: "new_cloud", label: t("Provider"), type: "select", search: true, required: true, options: names(t("Select a provider"), clouds.error ? [] : clouds.data), hint: clouds.error?.message,
        onChange: (v, set) => { setCloud(v); set("new_region", ""); } },
      { name: "new_region", label: t("Region"), type: "select", search: true, required: true, disabled: infra.clouds && !form.new_cloud, options: names(t("Select a region"), (infra.clouds && !form.new_cloud) || regions.error ? [] : regions.data), hint: regions.error?.message },
    ];
  };
  return { fields, send, renews: (infra?.configured && infra.name) || "" };
}

/** Where the scion repositories of a group, or the one of a project, are kept. */
export function ScionStorage({ scope, project, reload }: { scope: string; project?: boolean; reload?: () => void }) {
  const path = `${scope}/scion_storage`;
  const [running, setRunning] = useState(false);
  const { data: s, setData, error, reload: retry } = useApi<StorageSetting>(path, undefined, { poll: running && 2000 });
  const bucket = useBucket(true);
  const status = s?.status;
  const was = useRef(status);
  useEffect(() => {
    if (!status) return;
    if (was.current === "running" && status !== "running") {
      if (status === "success") toast.ok(t("Repository successfully moved"));
      reload?.();
    }
    was.current = status;
    setRunning(status === "running");
  }, [status, reload]);
  if (error) return <Failure error={error} />;
  if (!s) return null;
  const save = async ({ mode, ...form }: StorageForm) => {
    const put = (body: { type: "disk" } | BucketBody) => api.put<StorageSetting>(path, body);
    setData(mode === "inherited" ? await api.del<StorageSetting>(path) : mode === "disk" ? await put({ type: "disk" }) : await bucket.send(form, put));
  };
  const s3: Partial<Bucket> & { access_key?: string } = s.own && s.type === "s3" ? s : {};
  const own = s3.type === "s3";
  const kept = (form: StorageForm) => own && form.access_key === s3.access_key && form.endpoint === s3.endpoint;
  return (
    <Card title={project ? t("Storage of the scion repository") : t("Storage of the scion repositories")} sub={t("In an object storage, any instance of Gitness can serve them, and none has to keep a disk. The projects which use git always stay on the disk.")}>
      {s.current && (
        <p>
          {t("Now in: {place}", { place: where(s.current) })} {running && <Badge kind="info">{t("Moving")}</Badge>}
          {s.current.type === "s3" && <small className="muted"> · {t("{bucket} in the bucket, {database} in the database", { bucket: bytes(s.current.packs_size), database: bytes(s.current.journal_size) })}</small>}
        </p>
      )}
      {!s.own && s.inherited_from && <p>{t("Inherited from {group}: {place}", { group: s.inherited_from, place: where(s) })}</p>}
      {status === "failed" && <Alert kind="danger">{t("The move failed: {error}", { error: s.error! })}</Alert>}
      {s.settled === false && !running && <p><Action run={async () => setData(await api.post<StorageSetting>(`${path}/move`))} done={t("Move successfully started")}>{t("Move the repository to {place}", { place: where(s) })}</Action></p>}
      <Form key={`${s.own}-${s.type}-${s.bucket}-${s.access_key}`} onSubmit={save} done={t("Storage successfully saved")}
        values={{ mode: s.own ? s.type : "inherited", endpoint: s3.endpoint || "", region: s3.region || "", bucket: s3.bucket || "", folder: s3.folder || "", path_style: s3.path_style || "auto", access_key: s3.access_key || "", secret_key: "", create_bucket: false, import_bucket: false, existing: "" }}
        fields={(form) => [
          { name: "mode", label: t("Storage"), type: "radio", options: storageOptions() },
          ...(form.mode === "s3" ? bucket.fields(form, kept(form)) : []),
          own && bucket.renews && form.mode === "s3" && !form.create_bucket && !form.import_bucket && {
            name: "renew", render: () => (
              <p>
                <Action small confirm={t("{name} gives a new key to the bucket {bucket}, and Gitness keeps it. The current one stops working at once, wherever else it's used.", { name: bucket.renews, bucket: s3.bucket! })} done={t("Credentials successfully renewed")}
                  run={async () => { try { setData(await api.post<StorageSetting>(`${path}/key`)); } catch (e) { retry(); throw refusal(e, t("You don't have the right to renew the credentials of a bucket on the infrastructure"), t("This provider doesn't implement the renewal of the credentials: replace them by hand")); } }}>{t("Refresh the credentials")}</Action>
              </p>
            ),
          },
        ]}>
        <p className="muted">{t("The repositories move in the background, and are read-only meanwhile.")}</p>
      </Form>
    </Card>
  );
}
