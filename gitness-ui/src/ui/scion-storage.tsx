import { useEffect, useRef, useState } from "react";
import { t } from "../i18n";
import { api } from "../lib/api";
import { bytes } from "../lib/format";
import { useApi } from "../lib/useApi";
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
interface StorageForm {
  mode: string;
  endpoint: string;
  region: string;
  bucket: string;
  folder: string;
  path_style: string;
  access_key: string;
  secret_key: string;
}

export const where = (s?: Place | null) => (s?.type === "s3" ? [s.bucket, s.folder].filter(Boolean).join("/") + ` (${s.endpoint.replace(/^https?:\/\//, "")})` : t("Disk of the instance"));

export const storageOptions = (): Option[] => [
  ["inherited", t("Inherited"), t("The one of the closest group which has chosen, or else the disk of the instance.")],
  ["disk", t("Disk of the instance"), t("With several instances, they must share it.")],
  ["s3", t("Object storage (S3)"), t("A bucket of AWS, Scaleway, OVHcloud, SeaweedFS, MinIO…")],
];

/** The settings of a bucket. own: it already has its secret key. */
export const bucketFields = (own?: boolean): FormField[] => [
  { name: "endpoint", label: t("Address of the storage"), placeholder: "https://s3.fr-par.scw.cloud", dir: "ltr", hint: t("Empty for AWS.") },
  { name: "region", label: t("Region"), placeholder: "us-east-1", dir: "ltr" },
  { name: "bucket", label: t("Bucket"), required: true, dir: "ltr" },
  { name: "folder", label: t("Folder"), dir: "ltr", hint: t("Optional, when the bucket has something else.") },
  { name: "access_key", label: t("Access key"), required: true, autoComplete: "off", dir: "ltr" },
  { name: "secret_key", label: t("Secret key"), type: "password", required: !own, autoComplete: "new-password", dir: "ltr", hint: own && t("Leave it empty to keep the current one.") },
];

/** Where the scion repositories of a group, or the one of a project, are kept. */
export function ScionStorage({ scope, project, reload }: { scope: string; project?: boolean; reload?: () => void }) {
  const path = `${scope}/scion_storage`;
  const [running, setRunning] = useState(false);
  const { data: s, setData, error } = useApi<StorageSetting>(path, undefined, { poll: running && 2000 });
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
  const save = async ({ mode, secret_key, ...form }: StorageForm) => {
    setData(mode === "inherited" ? await api.del<StorageSetting>(path) : await api.put<StorageSetting>(path, mode === "disk" ? { type: "disk" } : { ...form, type: "s3", ...(secret_key && { secret_key }) }));
  };
  const s3: Partial<Bucket> & { access_key?: string } = s.own && s.type === "s3" ? s : {};
  const own = s3.type === "s3";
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
      <Form key={`${s.own}-${s.type}-${s.bucket}`} onSubmit={save} done={t("Storage successfully saved")}
        values={{ mode: s.own ? s.type : "inherited", endpoint: s3.endpoint || "", region: s3.region || "", bucket: s3.bucket || "", folder: s3.folder || "", path_style: s3.path_style || "auto", access_key: s3.access_key || "", secret_key: "" }}
        fields={(form) => [
          { name: "mode", label: t("Storage"), type: "radio", options: storageOptions() },
          ...(form.mode === "s3" ? bucketFields(own) : []),
        ]}>
        <p className="muted">{t("The repositories move in the background, and are read-only meanwhile.")}</p>
      </Form>
    </Card>
  );
}
