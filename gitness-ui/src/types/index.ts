// The answers of the API, as the interface reads them: the schemas of the API, with the details of the
// objects which they leave open.
import type * as Api from "./schemas";

export type * from "./schemas";

/** A type with some of its fields described again. */
export type With<T, More> = Omit<T, keyof More> & More;

/** Someone or something, as far as a name and a picture need. */
export interface Someone {
  id?: number | null;
  name?: string | null;
  username?: string;
  avatar_url?: string | null;
}

export type SessionState = With<Partial<Api.SessionState>, { user?: Api.User | null }>;
/** The configuration of the instance. All but the first two are missing when the API didn't answer. */
export type Config = Partial<Api.Config> & Pick<Api.Config, "signup_enabled" | "oidc">;

export interface Access {
  access_level: number;
  notification_level?: number;
}
export interface SharedGroup {
  group_id: number;
  group_name: string;
  group_full_path: string;
  group_access_level: number;
  expires_at?: string | null;
}
/** The names of an issue or of a merge request: "#1", "#1" and "group/project#1". */
export interface References {
  short: string;
  relative: string;
  full: string;
}
export interface TimeStats {
  time_estimate: number;
  total_time_spent: number;
  human_time_estimate: string | null;
  human_total_time_spent: string | null;
}
export interface TaskStatus {
  count: number;
  completed_count: number;
}

export type Project = With<Api.Project, {
  permissions?: { project_access?: Access | null; group_access?: Access | null };
  shared_with_groups?: SharedGroup[];
  forked_from_project?: Pick<Api.Project, "id" | "name" | "path" | "path_with_namespace" | "name_with_namespace" | "web_url" | "default_branch"> | null;
}>;
export type Group = With<Api.Group, { shared_with_groups?: SharedGroup[] }>;

export type Issue = With<Api.Issue, { references?: References; task_completion_status?: TaskStatus; time_stats?: TimeStats }>;
export type Epic = With<Api.Epic, { references?: References }>;
export type MergeRequest = With<Api.MergeRequest, {
  references?: References;
  task_completion_status?: TaskStatus;
  time_stats?: TimeStats;
  diff_refs?: { base_sha: string; head_sha: string; start_sha: string } | null;
  user?: { can_merge: boolean; can_update: boolean };
  head_pipeline?: Pipeline | null;
}>;

export type Commit = With<Api.Commit, { stats?: { additions: number; deletions: number; total: number }; last_pipeline?: Pipeline | null }>;
export type Branch = With<Api.Branch, { commit: Commit }>;
export type Tag = With<Api.Tag, { commit: Commit; release?: { tag_name: string; description: string | null } | null }>;

type PipelineDetails = "tag" | "before_sha" | "yaml_errors" | "user" | "started_at" | "finished_at" | "committed_at" | "duration" | "queued_duration" | "coverage";
/** A pipeline. The lists don't give its details. */
export type Pipeline = Omit<Api.Pipeline, PipelineDetails | "detailed_status"> & Partial<Pick<Api.Pipeline, PipelineDetails>> & {
  detailed_status?: { icon: string; text: string; label: string; group: string; details_path: string };
};
export type Status = Api.Pipeline["status"];
export interface Artifact {
  file_type: string;
  size: number;
  filename: string;
  file_format?: string | null;
}
export type Job = With<Api.Job, {
  needs?: string[] | null;
  artifacts: Artifact[];
  environment?: { name: string } | null;
  commit: Commit | null;
  pipeline: Pipeline;
}>;
