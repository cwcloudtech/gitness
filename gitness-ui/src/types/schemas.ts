// Made by tools/make-types.mjs from the schemas of the API: don't change it by hand.

export interface Error {
  /** What is wrong */
  message: string;
  /** Same thing for a missing or invalid parameter */
  error: string;
  /** Identifier of the request in the logs, for the errors 5xx */
  cid: string;
}

export interface Message {
  message: string;
}

export interface UserSummary {
  /** Identifier */
  id: number;
  /** Username */
  username: string;
  /** Name */
  name: string;
  /** State */
  state: "active" | "blocked";
  locked: boolean;
  public_email: string;
  avatar_url: string;
  /** Page of the interface */
  web_url: string;
}

export interface AccessLevel {
  /** Identifier */
  id: number;
  /** 0 nobody, 30 developers, 40 maintainers */
  access_level: number | null;
  access_level_description: string;
  user_id: number | null;
  group_id: number | null;
}

export interface User {
  /** Identifier */
  id: number;
  /** Name */
  name: string;
  /** Username */
  username: string;
  avatar_url: string | null;
  bio: string;
  bot: boolean;
  can_create_group: boolean;
  can_create_project: boolean;
  color_scheme_id: number;
  /** 1 light, 2 dark, 3 the one of the system, for one's own account */
  color_mode_id: number | null;
  /** The colors of the code in dark mode, for one's own account */
  dark_color_scheme_id: number | null;
  commit_email: string | null;
  confirmed_at: string | null;
  /** Creation */
  created_at: string;
  current_sign_in_at: string | null;
  discord: string;
  email: string;
  external: boolean;
  instance_role: "default" | "external_reporter";
  followers: number;
  following: number;
  github: string;
  identities: Record<string, unknown>[];
  /** Administrator */
  is_admin: boolean;
  is_followed: boolean;
  job_title: string;
  last_activity_on: string | null;
  last_sign_in_at: string | null;
  linkedin: string;
  local_time: string | null;
  location: string;
  locked: boolean;
  namespace_id: number | null;
  note: string | null;
  organization: string;
  preferred_language: string | null;
  private_profile: boolean;
  projects_limit: number;
  pronouns: string | null;
  public_email: string;
  /** State */
  state: "active" | "blocked";
  theme_id: number;
  /** For one's own account, what they chose: the others are the ones of the instance */
  chosen_appearance: string[];
  twitter: string;
  /** A second factor protects the account */
  two_factor_enabled: boolean;
  /** Page of the interface */
  web_url: string;
  website_url: string;
  work_information: string | null;
}

export interface AccessToken {
  /** Identifier */
  id: number;
  /** Name */
  name: string;
  active: boolean;
  /** Creation */
  created_at: string;
  /** Description, in Markdown */
  description: string | null;
  /** End of validity, none by default */
  expires_at: string | null;
  /** Exact end of a temporary token: the assistant's, or the AI prompt's */
  ends_at: string | null;
  last_used_at: string | null;
  revoked: boolean;
  scopes: string[];
  user_id: number;
  /** The token, given once at its creation */
  token: string;
}

export interface SSHKey {
  /** Identifier */
  id: number;
  /** Title */
  title: string;
  /** Creation */
  created_at: string;
  /** End of validity, none by default */
  expires_at: string | null;
  key: string;
  last_used_at: string | null;
  usage_type: string;
}

export interface Group {
  /** Identifier */
  id: number;
  /** Name */
  name: string;
  path: string;
  auto_devops_enabled: boolean | null;
  avatar_url: string | null;
  /** Creation */
  created_at: string;
  /** Description, in Markdown */
  description: string | null;
  emails_disabled: boolean;
  emails_enabled: boolean;
  full_name: string;
  /** Full path */
  full_path: string;
  lfs_enabled: boolean;
  mentions_disabled: boolean | null;
  organization_id: number;
  /** The packages and the container registry are available, for a single group */
  packages_enabled: boolean;
  parent_id: number | null;
  project_creation_level: string;
  request_access_enabled: boolean;
  require_two_factor_authentication: boolean;
  share_with_group_lock: boolean;
  shared_runners_setting: string;
  subgroup_creation_level: string;
  two_factor_grace_period: number;
  /** private, internal or public */
  visibility: "private" | "internal" | "public";
  /** Page of the interface */
  web_url: string;
}

export interface Project {
  /** Identifier */
  id: number;
  /** Name */
  name: string;
  path: string;
  _links: Record<string, unknown>;
  archived: boolean;
  auto_cancel_pending_pipelines: string;
  auto_devops_deploy_strategy: string;
  auto_devops_enabled: boolean;
  avatar_url: string | null;
  build_git_strategy: string;
  build_timeout: number;
  builds_access_level: string;
  can_create_merge_request_in: boolean;
  ci_config_path: string | null;
  ci_default_git_depth: number;
  container_registry_enabled: boolean;
  packages_enabled: boolean;
  /** Creation */
  created_at: string;
  creator_id: number;
  /** Default branch */
  default_branch: string;
  /** Description, in Markdown */
  description: string | null;
  empty_repo: boolean;
  /** Type of the repository */
  repository_type: "git" | "scion";
  /** Its type is changing: its branches and its tags are read-only */
  repository_converting: boolean;
  /** Address for the scion clients, for a scion project */
  scion_url: string | null;
  environments_access_level: string;
  forking_access_level: string;
  forks_count: number;
  /** The project it was forked from */
  forked_from_project: Project | null;
  group_runners_enabled: boolean;
  http_url_to_repo: string;
  import_status: string;
  issues_access_level: string;
  issues_enabled: boolean;
  jobs_enabled: boolean;
  keep_latest_artifact: boolean;
  /** Last activity */
  last_activity_at: string | null;
  lfs_enabled: boolean;
  /** With the parameter license */
  license: License | null;
  /** Page of its license */
  license_url: string | null;
  merge_commit_template: string | null;
  merge_method: "merge" | "rebase_merge" | "ff";
  merge_requests_access_level: string;
  merge_requests_enabled: boolean;
  name_with_namespace: string;
  namespace: Namespace;
  only_allow_merge_if_all_discussions_are_resolved: boolean;
  only_allow_merge_if_pipeline_succeeds: boolean;
  open_issues_count: number;
  /** Full path */
  path_with_namespace: string;
  permissions: Record<string, unknown>;
  public_jobs: boolean;
  readme_url: string;
  releases_access_level: string;
  /** Who reads the website of Pages: public is everyone */
  pages_access_level: string;
  remove_source_branch_after_merge: boolean;
  repository_access_level: string;
  request_access_enabled: boolean;
  shared_runners_enabled: boolean;
  snippets_access_level: string;
  snippets_enabled: boolean;
  squash_commit_template: string | null;
  squash_option: string;
  /** Registration token of its runners, for the maintainers */
  runners_token: string;
  /** {group_id, group_name, group_full_path, group_access_level, expires_at}, for one project only */
  shared_with_groups: Record<string, unknown>[];
  ssh_url_to_repo: string;
  star_count: number;
  tag_list: string[];
  topics: string[];
  updated_at: string;
  /** private, internal or public */
  visibility: "private" | "internal" | "public";
  /** Page of the interface */
  web_url: string;
  wiki_access_level: string;
  wiki_enabled: boolean;
  /** Only after a creation: why the skills of the groups could not be installed */
  skills_error: string | null;
}

export interface License {
  key: string;
  name: string;
  nickname: string | null;
  html_url: string | null;
  source_url: string | null;
}

export interface Namespace {
  /** Identifier */
  id: number;
  /** Name */
  name: string;
  path: string;
  avatar_url: string | null;
  /** Full path */
  full_path: string;
  kind: "user" | "group";
  parent_id: number | null;
  /** Page of the interface */
  web_url: string;
}

export interface CodeMatch {
  path: string;
  line: number;
  /** The line, cut around what was found when it is long */
  text: string;
}

export interface CommitSequence {
  /** Number of commits */
  count: number;
}

export interface Membership {
  /** Identifier of the project or of the group */
  source_id: number;
  source_name: string;
  /** Project, or Namespace for a group */
  source_type: string;
  source_full_path: string;
  /** 10 guest, 15 planner, 20 reporter, 30 developer, 40 maintainer, 50 owner */
  access_level: number;
  expires_at: string | null;
}

export interface Member {
  /** Identifier */
  id: number;
  /** Name */
  name: string;
  /** Username */
  username: string;
  /** 10 guest, 15 planner, 20 reporter, 30 developer, 40 maintainer, 50 owner */
  access_level: number;
  avatar_url: string | null;
  /** Creation */
  created_at: string;
  created_by: UserSummary | null;
  /** End of validity, none by default */
  expires_at: string | null;
  locked: boolean;
  membership_state: string;
  public_email: string;
  source_id: number;
  /** State */
  state: string;
  /** Page of the interface */
  web_url: string;
}

export interface Branch {
  /** Name */
  name: string;
  can_push: boolean;
  commit: Commit;
  default: boolean;
  developers_can_merge: boolean;
  developers_can_push: boolean;
  merged: boolean;
  protected: boolean;
  /** Page of the interface */
  web_url: string;
}

export interface Tag {
  /** Name */
  name: string;
  commit: Commit;
  /** Creation */
  created_at: string;
  message: string | null;
  protected: boolean;
  release: Record<string, unknown>;
  target: string;
}

export interface Commit {
  /** Identifier */
  id: string;
  /** Title */
  title: string;
  author_email: string;
  author_name: string;
  authored_date: string;
  /** Change, the same for all its revisions (scion projects) */
  change_id: string | null;
  /** Changeset (scion projects) */
  changeset_id: string | null;
  committed_date: string;
  committer_email: string;
  committer_name: string;
  /** Creation */
  created_at: string;
  extended_trailers: Record<string, unknown>;
  last_pipeline: Pipeline | null;
  message: string | null;
  parent_ids: string[];
  project_id: number;
  /** Short identifier */
  short_id: string;
  stats: Record<string, unknown>;
  status: string | null;
  trailers: Record<string, unknown>;
  /** Page of the interface */
  web_url: string;
  /** Account of the author */
  author: UserSummary | null;
}

export interface ContributorGraph {
  ref: string;
  /** Commits, without the merges */
  commits: number;
  /** Those of everyone */
  days: DayCommits[];
  contributors_count: number;
  /** The 100 biggest */
  contributors: Contributor[];
}

export interface Contributor {
  name: string;
  email: string;
  /** Their account */
  author: UserSummary | null;
  commits: number;
  days: DayCommits[];
}

export interface DayCommits {
  /** Day of the commit */
  date: string;
  commits: number;
}

export interface NetworkCommit {
  /** Identifier */
  id: string;
  /** Short identifier */
  short_id: string;
  /** Title */
  title: string;
  message: string;
  /** The first one is the branch it was made on */
  parent_ids: string[];
  /** The branches and tags which are at this commit */
  refs: NetworkRef[];
  /** Account of the author */
  author: UserSummary | null;
  author_name: string;
  author_email: string;
  authored_date: string;
  committer_name: string;
  committer_email: string;
  committed_date: string;
  created_at: string;
  trailers: Record<string, unknown>;
  extended_trailers: Record<string, unknown>;
  /** Page of the interface */
  web_url: string;
}

export interface NetworkRef {
  type: "branch" | "tag";
  name: string;
}

export interface Skill {
  name: string;
  /** When the agents should use it */
  description: string;
  /** Its file */
  path: string;
  /** Where it was installed from, null for the project's own */
  source: string | null;
  /** Commit, or digest of the index */
  revision: string | null;
  /** Why the agents can't read it */
  error: string | null;
}

export interface SkillText {
  name: string;
  /** When the agents should use it */
  description: string;
  /** Its file */
  path: string;
  /** Where it was installed from, null for the project's own */
  source: string | null;
  /** Commit, or digest of the index */
  revision: string | null;
  /** Why the agents can't read it */
  error: string | null;
  /** Text, in Markdown */
  content: string;
}

export interface SkillCommit {
  name: string;
  /** When the agents should use it */
  description: string;
  /** Its file */
  path: string;
  /** Where it was installed from, null for the project's own */
  source: string | null;
  /** Commit, or digest of the index */
  revision: string | null;
  /** Why the agents can't read it */
  error: string | null;
  /** null when nothing has changed */
  commit_id: string | null;
}

export interface SkillConfig {
  /** Name of the file, null without any */
  path: string | null;
  content: string;
  /** Skills of the groups of the project */
  group_skills: number;
}

export interface SkillSync {
  /** null when nothing has changed */
  commit_id: string | null;
  skills: SkillChange[];
}

export interface SkillChange {
  name: string;
  source: string;
  /** kept: the project has its own version */
  status: "added" | "updated" | "unchanged" | "removed" | "kept";
}

export interface GroupSkill {
  name: string;
  /** When the agents should use it */
  description: string;
  /** The group which has it */
  group: string;
  updated_at: string;
}

export interface GroupSkillText {
  name: string;
  /** When the agents should use it */
  description: string;
  /** The group which has it */
  group: string;
  updated_at: string;
  /** Text, in Markdown */
  content: string;
}

export interface GroupSkillConfig {
  content: string;
  /** The group which has it, null without any */
  group: string | null;
}

export interface RepositoryFile {
  file_name: string;
  file_path: string;
  /** Bytes */
  size: number;
  encoding: string;
  /** In Base64 */
  content: string;
  content_sha256: string;
  /** Branch, tag or commit */
  ref: string;
  blob_id: string;
  commit_id: string;
  /** The last commit which changed it */
  last_commit_id: string;
  execute_filemode: boolean;
}

export interface TreeEntry {
  /** Identifier */
  id: string;
  /** Name */
  name: string;
  path: string;
  mode: string;
  type: "tree" | "blob" | "commit";
}

export interface Diff {
  a_mode: string;
  b_mode: string;
  deleted_file: boolean;
  diff: string;
  new_file: boolean;
  new_path: string;
  old_path: string;
  renamed_file: boolean;
  too_large: boolean;
}

export interface ProtectedBranch {
  /** Identifier */
  id: number;
  /** Name */
  name: string;
  allow_force_push: boolean;
  code_owner_approval_required: boolean;
  merge_access_levels: AccessLevel[];
  push_access_levels: AccessLevel[];
}

export interface ProtectedTag {
  /** Name */
  name: string;
  create_access_levels: AccessLevel[];
}

export interface Issue {
  /** Identifier */
  id: number;
  /** Number in the project */
  iid: number;
  /** Title */
  title: string;
  assignee: UserSummary | null;
  assignees: UserSummary[];
  author: UserSummary;
  closed_at: string | null;
  closed_by: UserSummary | null;
  confidential: boolean;
  /** Creation */
  created_at: string;
  /** Description, in Markdown */
  description: string | null;
  discussion_locked: string | null;
  downvotes: number;
  due_date: string | null;
  has_tasks: boolean;
  imported: boolean;
  imported_from: string;
  issue_type: string;
  labels: string[];
  merge_requests_count: number;
  milestone: Milestone | null;
  moved_to_id: number | null;
  project_id: number;
  references: Record<string, unknown>;
  relative_position: number | null;
  service_desk_reply_to: string | null;
  severity: string | null;
  start_date: string | null;
  /** State */
  state: "opened" | "closed";
  subscribed: boolean;
  task_completion_status: Record<string, unknown>;
  time_stats: Record<string, unknown>;
  type: string | null;
  updated_at: string;
  upvotes: number;
  user_notes_count: number;
  /** Page of the interface */
  web_url: string;
  /** The epic of the issue */
  epic: EpicBrief | null;
  epic_iid: number | null;
  /** Its place in the epic, in the issues of an epic only */
  epic_issue_id: number | null;
}

export interface EpicBrief {
  /** Global identifier */
  id: number;
  /** Number in the group */
  iid: number;
  title: string;
  group_id: number;
  /** Page of the interface */
  url: string;
  reference: string;
}

export interface Epic {
  /** Global identifier */
  id: number;
  /** Identifier of its work item */
  work_item_id: number;
  /** Number in the group */
  iid: number;
  group_id: number;
  /** Global id of the parent epic */
  parent_id: number | null;
  parent_iid: number | null;
  parent: EpicBrief | null;
  title: string;
  /** Description, in Markdown */
  description: string | null;
  /** State */
  state: "opened" | "closed";
  confidential: boolean;
  /** Page of the interface */
  web_url: string;
  reference: string;
  references: Record<string, unknown>;
  author: UserSummary | null;
  /** Start date: the fixed one, or the first one of the children */
  start_date: string | null;
  start_date_is_fixed: boolean;
  start_date_fixed: string | null;
  start_date_from_inherited_source: string | null;
  start_date_from_milestones: string | null;
  /** Same as due_date */
  end_date: string | null;
  /** Due date: the fixed one, or the last one of the children */
  due_date: string | null;
  due_date_is_fixed: boolean;
  due_date_fixed: string | null;
  due_date_from_inherited_source: string | null;
  due_date_from_milestones: string | null;
  created_at: string;
  updated_at: string;
  closed_at: string | null;
  closed_by: UserSummary | null;
  /** Names of the labels */
  labels: string[];
  color: string;
  text_color: string;
  imported: boolean;
  imported_from: string;
  /** The epics and the issues below it, at all levels */
  descendant_counts: EpicCounts;
  _links: Record<string, unknown>;
}

export interface EpicCounts {
  opened_epics: number;
  closed_epics: number;
  opened_issues: number;
  closed_issues: number;
}

export interface MergeRequest {
  /** Identifier */
  id: number;
  /** Number in the project */
  iid: number;
  /** Title */
  title: string;
  approvals_before_merge: string | null;
  assignee: UserSummary | null;
  assignees: UserSummary[];
  author: UserSummary;
  blocking_discussions_resolved: boolean;
  changes_count: string | null;
  closed_at: string | null;
  closed_by: UserSummary | null;
  /** Creation */
  created_at: string;
  /** Description, in Markdown */
  description: string | null;
  /** mergeable, or what blocks the merge */
  detailed_merge_status: string;
  diff_refs: Record<string, unknown>;
  discussion_locked: string | null;
  downvotes: number;
  draft: boolean;
  first_contribution: boolean;
  first_deployed_to_production_at: string | null;
  force_remove_source_branch: boolean;
  has_conflicts: boolean;
  head_pipeline: Pipeline | null;
  imported: boolean;
  imported_from: string;
  labels: string[];
  latest_build_finished_at: string | null;
  latest_build_started_at: string | null;
  lock_version: number;
  merge_after: string | null;
  merge_commit_sha: string | null;
  merge_error: string | null;
  /** can_be_merged or cannot_be_merged */
  merge_status: string;
  merge_user: UserSummary | null;
  merge_when_pipeline_succeeds: boolean;
  merged_at: string | null;
  merged_by: UserSummary | null;
  milestone: Milestone | null;
  pipeline: Pipeline | null;
  prepared_at: string | null;
  project_id: number;
  reference: string | null;
  references: Record<string, unknown>;
  reviewers: UserSummary[];
  /** Commit */
  sha: string;
  should_remove_source_branch: string | null;
  source_branch: string;
  source_project_id: number | null;
  squash: boolean;
  squash_commit_sha: string | null;
  squash_on_merge: boolean;
  /** State */
  state: "opened" | "closed" | "merged" | "locked";
  subscribed: boolean;
  target_branch: string;
  target_project_id: number;
  task_completion_status: Record<string, unknown>;
  time_stats: Record<string, unknown>;
  updated_at: string;
  upvotes: number;
  user_notes_count: number;
  /** {can_merge, can_update}, for one merge request only */
  user: Record<string, unknown>;
  /** Page of the interface */
  web_url: string;
  work_in_progress: boolean;
}

export interface Note {
  /** Identifier */
  id: number;
  attachment: string | null;
  author: UserSummary;
  body: string;
  commands_changes: Record<string, unknown>;
  confidential: boolean;
  /** Creation */
  created_at: string;
  imported: boolean;
  imported_from: string;
  internal: boolean;
  noteable_id: number;
  noteable_iid: number | null;
  noteable_type: string;
  project_id: number;
  resolvable: boolean;
  system: boolean;
  system_note_icon: string;
  type: string | null;
  updated_at: string;
}

export interface Discussion {
  /** Identifier */
  id: string;
  individual_note: boolean;
  notes: Note[];
  resolvable: boolean;
}

export interface Label {
  /** Identifier */
  id: number;
  /** Name */
  name: string;
  archived: boolean;
  color: string;
  /** Description, in Markdown */
  description: string | null;
  description_html: string;
  is_project_label: boolean;
  priority: number | null;
  subscribed: boolean;
  text_color: string;
}

export interface LabelExport {
  kind: string;
  /** The labels: name, color, description, archived and, for a project, priority */
  labels: Record<string, unknown>[];
}

export interface LabelImport {
  /** The names of the new labels */
  created: string[];
  /** The names of the ones which were already there */
  replaced: string[];
  /** The names of the ones which a group above already gives, left as they are */
  kept: string[];
  /** {index, name, error} */
  errors: Record<string, unknown>[];
}

export interface Milestone {
  /** Identifier */
  id: number;
  /** Number in the project */
  iid: number;
  /** Title */
  title: string;
  /** Creation */
  created_at: string;
  /** Description, in Markdown */
  description: string | null;
  due_date: string | null;
  expired: boolean;
  project_id: number;
  start_date: string | null;
  /** State */
  state: "active" | "closed";
  updated_at: string;
  /** Page of the interface */
  web_url: string;
}

export interface Release {
  /** Name */
  name: string;
  _links: Record<string, unknown>;
  assets: Record<string, unknown>;
  author: UserSummary;
  commit: Commit;
  commit_path: string;
  /** Creation */
  created_at: string;
  /** Description, in Markdown */
  description: string | null;
  evidences: unknown[];
  milestones: Milestone[];
  released_at: string | null;
  tag_name: string;
  tag_path: string;
  upcoming_release: boolean;
}

export interface ReleaseLink {
  /** Identifier */
  id: number;
  /** Name */
  name: string;
  direct_asset_url: string;
  link_type: string;
  url: string;
}

export interface Event {
  /** Identifier */
  id: number;
  action_name: string;
  author: UserSummary;
  author_id: number;
  author_username: string;
  /** Creation */
  created_at: string;
  imported: boolean;
  imported_from: string;
  project: Record<string, unknown>;
  project_id: number;
  push_data: Record<string, unknown>;
  target_id: number | null;
  target_iid: number | null;
  target_title: string | null;
  target_type: string | null;
}

export interface Todo {
  /** Identifier */
  id: number;
  action_name: string;
  author: UserSummary;
  body: string;
  /** Creation */
  created_at: string;
  project: Record<string, unknown>;
  /** State */
  state: string;
  target: Record<string, unknown>;
  target_type: string | null;
  target_url: string;
  updated_at: string;
}

export interface Webhook {
  /** Identifier */
  id: number;
  /** Name */
  name: string | null;
  alert_status: string;
  branch_filter_strategy: string;
  confidential_issues_events: boolean;
  confidential_note_events: boolean;
  /** Creation */
  created_at: string;
  custom_headers: unknown[];
  custom_webhook_template: string | null;
  deployment_events: boolean;
  /** Description, in Markdown */
  description: string | null;
  disabled_until: string | null;
  emoji_events: boolean;
  enable_ssl_verification: boolean;
  feature_flag_events: boolean;
  issues_events: boolean;
  job_events: boolean;
  merge_requests_events: boolean;
  milestone_events: boolean;
  note_events: boolean;
  pipeline_events: boolean;
  project_id: number;
  push_events: boolean;
  push_events_branch_filter: string | null;
  releases_events: boolean;
  repository_update_events: boolean;
  resource_access_token_events: boolean;
  signing_token_present: boolean;
  tag_push_events: boolean;
  token_present: boolean;
  url: string;
  url_variables: unknown[];
  wiki_page_events: boolean;
}

export interface Variable {
  /** Description, in Markdown */
  description: string | null;
  environment_scope: string;
  hidden: boolean;
  key: string;
  masked: boolean;
  protected: boolean;
  raw: boolean;
  value: string;
  variable_type: "env_var" | "file";
  /** The value is a path in the Vault of the instance */
  vault: boolean;
}

export interface Infrastructure {
  /** The provider which creates the buckets and the registries, blank without any */
  active: string;
  providers: InfrastructureProvider[];
}

export interface InfrastructureProvider {
  id: string;
  name: string;
  /** It's connected */
  configured: boolean;
  /** The one which creates the buckets and the registries: the first one which is configured */
  active: boolean;
  /** It has the address and the key of the e-mail provider of the same name */
  reuse_mail: boolean;
  /** The e-mail provider of the same name is set, and its connection works here too */
  mail_configured: boolean;
  /** Its address there */
  mail_url: string | null;
  /** Its own address, blank for the usual one */
  url: string;
  default_url: string;
  /** It has a key of its own */
  key_set: boolean;
}

export interface InfrastructureAccess {
  configured: boolean;
  name: string | null;
  /** It has several clouds: a bucket needs one of them */
  clouds: boolean;
  /** The caller can import what the provider already has */
  imports: boolean;
}

export interface InfrastructureName {
  name: string;
}

export interface InfrastructureExisting {
  /** What existing takes to import it */
  id: string;
  name: string;
  /** Its cloud, when the provider has several of them */
  cloud: string;
  region: string;
  /** Its address */
  endpoint: string;
  /** The provider has its key. Else it's asked for */
  key_set: boolean;
}

export interface ArtifactStore {
  /** The images and the charts, the packages, or the websites */
  kind: "registry" | "packages" | "pages";
  /** There's one here, its own or the one of a group */
  enabled: boolean;
  /** It's set here, and not in a group */
  own: boolean;
  /** The group which has it */
  inherited_from: string | null;
  /** The infrastructure provider which created it, blank when an owner gave the bucket */
  provider: string;
  /** Its cloud, when the provider has several of them */
  cloud: string;
  region: string;
  /** Its address */
  endpoint: string;
  /** The name which the provider gave it */
  name: string;
  /** Its folder in the bucket, blank for the whole bucket */
  folder: string;
  /** auto, true or false: whether the bucket is in the path of the address */
  path_style: string;
  /** The images are in a bucket, which Gitness makes a registry of */
  on_bucket: boolean;
  /** Gitness has its key. Else it's asked for */
  key_set: boolean;
  /** Where it's set only */
  access_key: string | null;
  /** It has images, packages or websites, where it's set only */
  used: boolean;
  created_at: string | null;
}

export interface PagesDeployment {
  /** Identifier */
  id: number;
  created_at: string;
  url: string | null;
  /** Blank for the website itself, else the one of a preview */
  path_prefix: string;
  /** The directory which the job published */
  root_directory: string;
  /** It's served. Else it can be put back */
  online: boolean;
  file_count: number;
  /** Bytes, unpacked */
  size: number;
  /** The branch or the tag of the job */
  ref: string;
  job_id: number | null;
  expires_at: string | null;
  /** When it was replaced, or taken offline */
  deleted_at: string | null;
}

export interface Pages {
  url: string | null;
  is_unique_domain_enabled: boolean;
  force_https: boolean;
  primary_domain: string | null;
  deployments: PagesDeployment[];
}

export interface PagesProblem {
  job_id: number;
  message: string;
  created_at: string;
}

export interface PagesSite {
  /** The instance has a domain for the websites */
  configured: boolean;
  /** There's a bucket for them, here or in a group */
  ready: boolean;
  url: string | null;
  access_level: "disabled" | "private" | "enabled" | "public";
  /** Anyone can read it */
  public: boolean;
  /** It's served, when it's published. A private website isn't when all of them have the same host */
  served: boolean;
  /** The largest size in bytes, 0 without any limit */
  max_size: number;
  /** The ones online. For the developers, also the ones which can be put back */
  deployments: PagesDeployment[];
  /** Why the last job wasn't published, for the developers */
  problem: PagesProblem | null;
}

export interface PagesDomain {
  domain: string;
  url: string;
  project_id: number;
  verified: boolean;
  verification_code: string;
  /** The name of the TXT record which proves the domain */
  verification_record: string;
  /** Its content */
  verification_value: string;
  /** It's verified again before */
  enabled_until: string | null;
  /** The certificates are the ones of the proxy */
  auto_ssl_enabled: boolean;
}

export interface ContainerRepository {
  /** Identifier */
  id: number;
  /** Its name in the project, blank for the one of the project itself */
  name: string;
  path: string;
  project_id: number;
  project_path: string;
  /** What docker pulls */
  location: string;
  created_at: string;
  /** The last push of a tag */
  updated_at: string;
  /** When it's asked for: null when the registry doesn't answer */
  tags_count: number | null;
  /** When they are asked for */
  tags: ContainerTag[] | null;
  cleanup_policy_started_at: string | null;
  status: string | null;
}

export interface ContainerTag {
  name: string;
  path: string;
  location: string;
}

export interface ContainerTagDetails {
  name: string;
  path: string;
  location: string;
  digest: string;
  revision: string;
  short_revision: string;
  /** Bytes */
  total_size: number;
  created_at: string | null;
  platforms: string[];
  kind: "image" | "helm";
}

export interface PackagePipeline {
  id: number;
  project_id: number;
  web_url: string;
}

export interface PackageTag {
  id: number;
  version: string;
  created_at: string;
  tags: string[];
}

export interface Package {
  /** Identifier */
  id: number;
  name: string;
  version: string | null;
  package_type: "npm" | "maven" | "nuget" | "pypi" | "composer" | "generic" | "terraform_module";
  status: string;
  created_at: string;
  last_downloaded_at: string | null;
  project_id: number;
  project_path: string;
  tags: string[];
  /** Bytes of all its files */
  size: number;
  creator_id: number | null;
  /** The pipeline which published it */
  pipeline: PackagePipeline | null;
}

export interface PackageDetails {
  /** Identifier */
  id: number;
  name: string;
  version: string | null;
  package_type: "npm" | "maven" | "nuget" | "pypi" | "composer" | "generic" | "terraform_module";
  status: string;
  created_at: string;
  last_downloaded_at: string | null;
  project_id: number;
  project_path: string;
  tags: string[];
  /** Bytes of all its files */
  size: number;
  creator_id: number | null;
  /** The pipeline which published it */
  pipeline: PackagePipeline | null;
  /** The other versions */
  versions: PackageTag[];
}

export interface PackageFile {
  /** Identifier */
  id: number;
  package_id: number;
  file_name: string;
  /** Bytes */
  size: number;
  file_md5: string;
  file_sha1: string;
  file_sha256: string;
  created_at: string;
}

export interface Vault {
  configured: boolean;
  url: string | null;
  /** Accept a certificate which can't be checked */
  insecure: boolean;
  /** The maintainers can make their own variables read Vault */
  maintainers: boolean;
  /** Variables of the projects which read it */
  project_variables: number;
  /** Those of the groups */
  group_variables: number;
  /** Those of the instance */
  instance_variables: number;
  created_at: string | null;
  updated_at: string | null;
}

export interface VaultItem {
  name: string;
  /** With a slash at the end for a folder */
  path: string;
  folder: boolean;
  /** Description of an engine */
  description: string;
}

export interface VaultEntry {
  key: string;
  value: string;
  /** The value is JSON: a number, a list... */
  json: boolean;
}

export interface VaultSecret {
  path: string;
  entries: VaultEntry[];
  /** In a KV engine of version 2 */
  versioned: boolean;
  version: number | null;
  /** The last version is deleted, not the older ones */
  deleted: boolean;
  updated_at: string | null;
}

export interface VaultWrap {
  /** Reads the secret, once */
  token: string;
  expires_at: string;
}

export interface VaultAccess {
  configured: boolean;
  /** The caller can make a variable read Vault */
  allowed: boolean;
}

export interface WikiPage {
  /** Title */
  title: string;
  format: string;
  slug: string;
  wiki_page_meta_id: string | null;
}

export interface AwardEmoji {
  /** Identifier */
  id: number;
  /** Name */
  name: string;
  awardable_id: number;
  awardable_type: string;
  /** Creation */
  created_at: string;
  updated_at: string;
  url: string | null;
  user: Record<string, unknown>;
}

export interface DeployKey {
  /** Identifier */
  id: number;
  /** Title */
  title: string;
  can_push: boolean;
  /** Creation */
  created_at: string;
  /** End of validity, none by default */
  expires_at: string | null;
  /** MD5 */
  fingerprint: string | null;
  fingerprint_sha256: string | null;
  key: string;
  last_used_at: string | null;
  usage_type: string;
}

export interface Compare {
  commit: Commit;
  commits: Commit[];
  compare_same_ref: boolean;
  compare_timeout: boolean;
  diffs: Diff[];
  /** Page of the interface */
  web_url: string;
}

export interface Pipeline {
  /** Identifier */
  id: number;
  /** Number in the project */
  iid: number;
  project_id: number;
  /** Commit */
  sha: string;
  /** Branch or tag */
  ref: string;
  /** State */
  status: "created" | "waiting_for_resource" | "preparing" | "pending" | "running" | "success" | "failed" | "canceled" | "skipped" | "manual" | "scheduled";
  /** What started it */
  source: string;
  /** Creation */
  created_at: string;
  updated_at: string;
  /** Page of the interface */
  web_url: string;
  name: string | null;
  /** For one pipeline only, as what follows */
  tag: boolean;
  before_sha: string | null;
  yaml_errors: string | null;
  user: UserSummary | null;
  started_at: string | null;
  finished_at: string | null;
  committed_at: string | null;
  /** Seconds */
  duration: number | null;
  /** Seconds */
  queued_duration: number | null;
  coverage: string | null;
  /** {icon, text, label, group, details_path} */
  detailed_status: Record<string, unknown>;
}

export interface Job {
  /** Identifier */
  id: number;
  /** Name */
  name: string;
  /** Stage */
  stage: string;
  /** State */
  status: "created" | "waiting_for_resource" | "preparing" | "pending" | "running" | "canceling" | "success" | "failed" | "canceled" | "skipped" | "manual" | "scheduled";
  /** Branch or tag */
  ref: string;
  tag: boolean;
  allow_failure: boolean;
  /** Creation */
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
  /** Seconds */
  duration: number | null;
  /** Seconds */
  queued_duration: number | null;
  coverage: number | null;
  erased_at: string | null;
  scheduled_at: string | null;
  when: string | null;
  /** It waits for someone */
  manual: boolean;
  /** {name} */
  environment: Record<string, unknown> | null;
  /** The jobs it waits for, in the graph of a pipeline only */
  needs: string[] | null;
  user: UserSummary | null;
  commit: Commit;
  pipeline: Pipeline;
  /** Page of the interface */
  web_url: string;
  artifacts: Record<string, unknown>[];
  runner: Runner | null;
  artifacts_expire_at: string | null;
  tag_list: string[];
  failure_reason: string | null;
}

export interface Runner {
  /** Identifier */
  id: number;
  /** Description */
  description: string;
  active: boolean;
  paused: boolean;
  is_shared: boolean;
  runner_type: "instance_type" | "group_type" | "project_type";
  name: string | null;
  online: boolean;
  status: "online" | "offline" | "stale" | "never_contacted" | "paused";
  /** The same one, also when the runner is paused */
  contact_status: "online" | "offline" | "stale" | "never_contacted";
  tag_list: string[];
  /** You are an administrator, or an owner of the group or of the project of the runner. Not in the lists of jobs */
  user_is_owner: boolean;
  /** In the lists, the jobs it does now: id, name, project, started_at, web_url and pipeline (id, web_url) */
  running_jobs: Record<string, unknown>[];
}

export interface SessionState {
  /** A second factor is expected, by POST /v1/session/mfa */
  mfa_required: boolean;
  /** Who is signed in */
  user: User | null;
  /** A second factor has to be added */
  mfa_setup: MFARequired | null;
}

export interface MFARequired {
  code: string;
  /** The delay is over: only the second factor can be set */
  enforced: boolean;
  reason: "global" | "admin" | "group";
  /** The groups which ask for it */
  groups: string[];
  /** End of the delay */
  deadline: string;
}

export interface Metric {
  name: string;
  type: "counter" | "gauge" | "histogram" | "summary" | "untyped";
  /** What it is */
  help: string;
  labels: Record<string, unknown>;
  /** None for a histogram or a summary */
  value: number | null;
  /** How many measures a histogram or a summary has */
  count: number | null;
  /** Their sum */
  sum: number | null;
}

export interface MetricLabel {
  name: string;
  value: string;
  /** How many series have it */
  series: number;
}

export interface PublicAppearance {
  /** Name shown beside the logo */
  title: string;
  /** Logo of the sign-in page */
  logo: string | null;
  /** Logo of the top bar */
  header_logo: string | null;
  /** Icon of the tab */
  favicon: string | null;
  /** Theme of who didn't choose one: default, indigo, blue, green, red, gray, or empty */
  theme: string;
  /** light, dark, auto, or empty */
  color_mode: string;
  /** Colors of the code in light mode: white, dark, solarized-light, solarized-dark, monokai, dracula, none, or empty */
  code_theme: string;
  /** The same in dark mode */
  dark_code_theme: string;
  /** Address of the custom CSS, empty without any */
  css: string;
}

export interface Appearance {
  /** Name shown beside the logo */
  title: string;
  /** Logo of the sign-in page */
  logo: string | null;
  /** Logo of the top bar */
  header_logo: string | null;
  /** Icon of the tab */
  favicon: string | null;
  /** Theme of who didn't choose one, empty for none */
  theme: string;
  color_mode: string;
  code_theme: string;
  dark_code_theme: string;
  /** Comes last: it wins over every theme */
  custom_css: string;
  /** The search engines are asked not to index the instance */
  noindex: boolean;
  updated_at: string | null;
}

export interface GitLabAppearance {
  title: string;
  description: string;
  logo: string | null;
  header_logo: string | null;
  favicon: string | null;
}

export interface ApplicationSettings {
  signup_enabled: boolean;
  signup_role: "default" | "external_reporter";
  /** GITNESS_SIGNUP_ENABLED is set */
  signup_set_by_environment: boolean;
  email_confirmation_setting: "off" | "soft" | "hard";
  require_admin_approval_after_user_signup: boolean;
  password_authentication_enabled_for_web: boolean;
  password_authentication_enabled_for_git: boolean;
  disable_password_authentication_for_users_with_sso_identities: boolean;
  require_two_factor_authentication: boolean;
  require_admin_two_factor_authentication: boolean;
  /** Hours */
  two_factor_grace_period: number;
  /** Names of the identities table */
  disabled_oauth_sign_in_sources: string[];
  domain_allowlist: string[];
  domain_denylist: string[];
  domain_denylist_enabled: boolean;
  email_restrictions_enabled: boolean;
  email_restrictions: string;
  user_default_external: boolean;
  user_default_internal_regex: string;
}

export interface Session {
  /** Identifier */
  id: number;
  /** Address */
  ip: string;
  /** Browser */
  user_agent: string;
  /** Creation */
  created_at: string;
  last_seen_at: string;
  expires_at: string;
  /** The session of this request */
  current: boolean;
}

export interface MFA {
  /** Identifier */
  id: number;
  /** Name */
  name: string;
  /** In use, once a first code was given */
  confirmed: boolean;
  recovery_codes_left: number;
  /** Creation */
  created_at: string;
}

export interface MFASetup {
  /** Identifier */
  id: number;
  /** Name */
  name: string;
  confirmed: boolean;
  /** Secret, to type in the app */
  secret: string;
  /** Address held by the QR code */
  otpauth_url: string;
  /** PNG picture, as a data: address */
  qr_code: string;
}

export interface MFAConfirmed {
  /** Identifier */
  id: number;
  /** Name */
  name: string;
  confirmed: boolean;
  /** One-time codes, given once: null when others are left */
  recovery_codes: string[] | null;
}

export interface Config {
  version: string;
  signup_enabled: boolean;
  /** The sign-in with a password */
  password_enabled: boolean;
  /** The instance sends e-mails */
  mail_enabled: boolean;
  /** A forgotten password can be changed by e-mail */
  password_reset: boolean;
  oidc: OIDCProvider[];
  /** The SAML provider of the sign-in, null without one */
  saml: SAMLProvider | null;
  /** The search engines are asked not to index the instance */
  noindex: boolean;
  appearance: PublicAppearance;
}

export interface SAMLProvider {
  /** Name of the button */
  name: string;
}

export interface Identity {
  /** Provider */
  id: string;
  /** Name of the provider */
  name: string;
  /** My account is linked to this provider */
  linked: boolean;
}

export interface Redirection {
  /** Address which the browser opens */
  redirect_to: string;
}

export interface Application {
  /** Identifier */
  id: number;
  /** The client_id */
  application_id: string;
  application_name: string;
  /** Return addresses, one per line */
  callback_url: string;
  /** It can keep its secret */
  confidential: boolean;
  /** The users aren't asked to accept it */
  trusted: boolean;
  scopes: string[];
  /** null for the applications of the instance */
  owner_type: "user" | "group" | null;
  owner_id: number | null;
  /** Creation */
  created_at: string;
  /** The client_secret, given once: at the creation and when it's renewed */
  secret: string | null;
}

export interface AuthorizedApplication {
  /** Identifier */
  id: number;
  name: string;
  scopes: string[];
  authorized_at: string;
  /** null for the applications of the instance */
  owner: ApplicationOwner | null;
}

export interface ApplicationOwner {
  kind: "user" | "group";
  name: string;
  path: string;
  web_url: string;
}

export interface OAuthDecision {
  /** Where the browser goes */
  redirect_to: string | null;
  /** The user has to sign in first */
  sign_in: boolean | null;
  /** The code, for an application without a return address */
  code: string | null;
  /** The application which the user has to accept */
  application: ApplicationToAccept | null;
  /** What it asks */
  scopes: string[] | null;
  /** The site which gets the answer */
  returns_to: string | null;
}

export interface ApplicationToAccept {
  name: string;
  owner: ApplicationOwner | null;
  created_at: string;
}

export interface OAuthToken {
  access_token: string;
  token_type: string;
  /** Seconds */
  expires_in: number;
  refresh_token: string;
  scope: string;
  /** Seconds since 1970 */
  created_at: number;
  /** With the scope openid */
  id_token: string | null;
}

export interface OAuthUser {
  /** Identifier of the user */
  sub: string;
  name: string;
  nickname: string;
  preferred_username: string;
  given_name: string | null;
  family_name: string | null;
  /** The real address with the scope email, else the public one */
  email: string | null;
  email_verified: boolean | null;
  website: string | null;
  profile: string;
  picture: string;
  /** Paths of the groups, and of the ones below them */
  groups: string[];
}

export interface SAMLServer {
  entity_id: string;
  metadata_url: string;
  sso_url: string;
  /** In PEM */
  certificate: string;
  /** SHA-256 */
  fingerprint: string;
  /** End of the certificate */
  expires_at: string;
}

export interface SAMLApplication {
  /** Identifier */
  id: number;
  name: string;
  entity_id: string;
  acs_url: string;
  name_id: "persistent" | "email" | "username";
  /** The assertions are encrypted for it */
  certificate: string | null;
  /** Creation */
  created_at: string;
  updated_at: string;
}

export interface OIDCProvider {
  id: "google" | "github" | "keycloak";
  /** Name of the button */
  name: string;
}

export interface Health {
  status: "ok" | "failed";
  /** Readiness only */
  database: "ok" | "failed";
}

export interface Manifest {
  version: string;
}

export interface Integration {
  /** Identifier */
  id: number | null;
  title: string;
  slug: string;
  active: boolean;
  /** From a group or from the instance */
  inherited: boolean;
  /** A group or the instance has these notifications */
  default_exists: boolean;
  push_events: boolean;
  tag_push_events: boolean;
  issues_events: boolean;
  confidential_issues_events: boolean;
  merge_requests_events: boolean;
  note_events: boolean;
  confidential_note_events: boolean;
  pipeline_events: boolean;
  /** Start and result of the bump rules */
  bump_events: boolean;
  /** Start and result of the mirror rules */
  mirror_events: boolean;
  /** Empty: the address of the webhook is a secret */
  properties: Record<string, unknown>;
  /** Creation */
  created_at: string | null;
  updated_at: string | null;
}

export interface AIProvider {
  /** Value of provider */
  name: string;
  label: string;
  default_url: string;
  default_model: string;
  /** Proposals */
  models: string[];
  key_hint: string;
}

export interface AIConnection {
  /** Identifier */
  id: number;
  /** Name */
  name: string;
  provider: string;
  model: string;
  /** Shared by someone else: only its name, provider, model and owner are given */
  shared: boolean;
  /** A coding agent is behind it, for the pages of the projects */
  code_harness: boolean;
  /** {id, username, name}, for a shared one */
  owner: Record<string, unknown> | null;
  base_url: string;
  max_tokens: number;
  position: number;
  /** {standard, token_url, client_id, key_id, scopes, credentials_kind} */
  oidc: Record<string, unknown> | null;
  /** {standard} */
  litellm: Record<string, unknown> | null;
  /** A key is stored */
  has_token: boolean;
  has_credentials: boolean;
  has_p12_password: boolean;
  /** {name, has_value} */
  headers: Record<string, unknown>[];
  /** For one subscription only */
  shares: AIShare[];
  /** Creation */
  created_at: string;
  updated_at: string;
}

export interface AIShare {
  /** Identifier */
  id: number;
  /** {id, username, name} */
  user: Record<string, unknown> | null;
  /** {id, full_path, name} */
  group: Record<string, unknown> | null;
}

export interface AIPipelineFix {
  /** The failed pipelines go to a code harness */
  enabled: boolean;
  /** The setting is the one of this project or of this group, not an inherited one */
  own: boolean;
  /** Path of the group which gives the setting */
  inherited_from: string | null;
  /** The owner who switched it on: their subscription, and their rights */
  user: UserSummary | null;
  /** Why it doesn't work any more: no active account, not an owner any more, or no subscription with the code harness */
  problem: "nobody" | "not_owner" | "no_harness" | null;
}

export interface AIAutoDev {
  /** The open issues with the label todo go to a code harness */
  enabled: boolean;
  /** The setting is the one of this project or of this group, not an inherited one */
  own: boolean;
  /** Path of the group which gives the setting */
  inherited_from: string | null;
  /** The owner who switched it on: their subscription, and their rights */
  user: UserSummary | null;
  /** Why it doesn't work any more: no active account, not an owner any more, or no subscription with the code harness */
  problem: "nobody" | "not_owner" | "no_harness" | null;
}

export interface AIFix {
  /** Identifier */
  id: number;
  pipeline_id: number;
  /** success: the work is over, its answer tells the result */
  status: "pending" | "running" | "success" | "failed";
  /** What the harness answered, in Markdown */
  answer: string;
  /** Whose subscription it used */
  user: UserSummary | null;
  created_at: string;
  finished_at: string | null;
}

export interface AITest {
  ok: boolean;
  /** Status of the provider */
  http_code: number | null;
  duration_ms: number;
  model: string;
  endpoint: string;
  /** What failed */
  step: "token" | "model";
  /** Answer of the provider, without the secrets */
  body: string;
  /** First characters of the model's answer */
  answer: string;
  /** What was sent, to try again with curl: the secrets are placeholders */
  request: AIRequest | null;
  /** OIDC only */
  token_request: AIRequest | null;
  /** Identifier of the request in the logs */
  cid: string;
}

export interface AIRequest {
  method: string;
  url: string;
  headers: Record<string, unknown>;
  body: string;
}

export interface AIUsage {
  input: number;
  output: number;
  cached: number;
}

export interface AIAnswer {
  /** Answer, in Markdown */
  message: string;
  /** Tokens consumed */
  usage: AIUsage;
  model: string;
  provider: string;
  /** Name of the subscription */
  connection: string;
  conversation_id: number;
  /** Title of the conversation */
  title: string;
  /** A code harness answered */
  code: boolean;
}

export interface AIConversation {
  /** Identifier */
  id: number;
  /** Title */
  title: string;
  /** Path of the project, with a code harness */
  project: string | null;
  /** Creation */
  created_at: string;
  updated_at: string;
  /** For one conversation only */
  exchanges: AIExchange[];
}

export interface AIExchange {
  /** Identifier */
  id: number;
  question: string;
  /** In Markdown */
  answer: string;
  provider: string;
  model: string;
  connection: string;
  usage: AIUsage;
  /** Creation */
  created_at: string;
}

export interface TerminalToken {
  /** Identifier of the token */
  id: number;
  name: string;
  /** The token */
  token: string;
  /** Seconds before its end */
  expires_in: number;
}

export interface AIPrompt {
  lng: "en" | "fr";
  /** Text to paste, the token included */
  prompt: string;
  /** Identifier of the token */
  key_id: number;
  key_name: string;
  expires_at: string;
}

export interface AIAdapterAnswer {
  status: string;
  /** Answer, in Markdown */
  message: string;
  usage: AIAdapterUsage;
}

export interface AIAdapterUsage {
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
}

export interface MCPAnswer {
  jsonrpc: string;
  /** Identifier of the request */
  id: unknown;
  result: Record<string, unknown>;
  /** {code, message} */
  error: Record<string, unknown>;
}

export interface DeployToken {
  /** Identifier */
  id: number;
  /** Name */
  name: string;
  /** Login of git */
  username: string;
  /** End of validity, none by default */
  expires_at: string | null;
  revoked: boolean;
  expired: boolean;
  scopes: string[];
  /** The token, given once at its creation */
  token: string;
}

export interface Board {
  /** Identifier */
  id: number;
  /** Name */
  name: string;
  lists: BoardList[];
}

export interface BoardExport {
  kind: string;
  /** The boards: name, hide_backlog_list, hide_closed_list and lists, the names of their labels in order */
  boards: Record<string, unknown>[];
}

export interface BoardImport {
  /** The names of the new boards */
  created: string[];
  /** The names of the ones which were already there */
  replaced: string[];
  /** The names of the labels which were missing, created with a random color */
  labels: string[];
  /** {index, name, error} */
  errors: Record<string, unknown>[];
}

export interface BoardList {
  /** Identifier */
  id: number;
  label: Label | null;
  position: number;
}

export interface PipelineSchedule {
  /** Identifier */
  id: number;
  /** Description */
  description: string;
  /** Branch or tag */
  ref: string;
  /** Cron expression */
  cron: string;
  /** Time zone */
  cron_timezone: string;
  /** Next pipeline */
  next_run_at: string | null;
  active: boolean;
  /** Creation */
  created_at: string;
  updated_at: string;
  /** Its pipelines run with their rights */
  owner: UserSummary;
  last_pipeline: Pipeline | null;
  /** Only for the owner and the maintainers */
  variables: Variable[] | null;
}

export interface Trigger {
  /** Identifier */
  id: number;
  /** Token: whole for its owner only */
  token: string;
  /** Description */
  description: string;
  /** Creation */
  created_at: string;
  updated_at: string;
  last_used: string | null;
  /** Never when it's null */
  expires_at: string | null;
  owner: UserSummary;
}

export interface Environment {
  /** Identifier */
  id: number;
  /** Name */
  name: string;
  /** Name fit for an address */
  slug: string;
  external_url: string | null;
  /** Tier */
  tier: "production" | "staging" | "testing" | "development" | "other";
  /** State */
  state: "available" | "stopping" | "stopped";
  auto_stop_at: string | null;
  description: string | null;
  /** Creation */
  created_at: string;
  updated_at: string;
  last_deployment: Deployment | null;
}

export interface Deployment {
  /** Identifier */
  id: number;
  /** Number in the project */
  iid: number;
  /** Branch or tag */
  ref: string;
  /** Commit */
  sha: string;
  /** Creation */
  created_at: string;
  updated_at: string;
  user: UserSummary;
  environment: Record<string, unknown>;
  /** The job which deployed */
  deployable: Job | null;
  /** State */
  status: "created" | "running" | "success" | "failed" | "canceled" | "skipped" | "blocked";
}

export interface CommitStatus {
  /** Identifier */
  id: number;
  /** Commit */
  sha: string;
  /** Branch or tag */
  ref: string;
  /** State */
  status: "pending" | "running" | "success" | "failed" | "canceled" | "skipped";
  /** Name */
  name: string;
  target_url: string | null;
  description: string | null;
  /** Creation */
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
  allow_failure: boolean;
  coverage: number | null;
  pipeline_id: number;
  author: UserSummary;
}

export interface LintResult {
  valid: boolean;
  /** What prevents the pipelines */
  errors: string[];
  warnings: string[];
  /** Configuration with its includes */
  merged_yaml: string | null;
  /** Included files */
  includes: Record<string, unknown>[];
  /** With include_jobs */
  jobs: Record<string, unknown>[] | null;
}

export interface Upload {
  /** Identifier */
  id: number;
  alt: string;
  /** Path in the project */
  url: string;
  full_path: string;
  /** Text to insert */
  markdown: string;
}

export interface RunnerToken {
  /** Identifier */
  id: number | null;
  /** Token of the runner */
  token: string;
  token_expires_at: string | null;
}

export interface JobRequest {
  /** Job */
  id: number;
  /** Token of the job */
  token: string;
  allow_git_fetch: boolean;
  /** Name, stage, project */
  job_info: Record<string, unknown>;
  /** Address, reference and commit to fetch */
  git_info: Record<string, unknown>;
  /** Timeout, address of the log */
  runner_info: Record<string, unknown>;
  /** key, value, public, file, masked, raw */
  variables: Record<string, unknown>[];
  /** Scripts to run */
  steps: Record<string, unknown>[];
  hooks: Record<string, unknown>[];
  /** Image of the container */
  image: Record<string, unknown>;
  /** Containers of the services */
  services: Record<string, unknown>[];
  /** Files to send */
  artifacts: Record<string, unknown>[];
  cache: Record<string, unknown>[];
  credentials: Record<string, unknown>[];
  /** Jobs whose files are needed */
  dependencies: Record<string, unknown>[];
  features: Record<string, unknown>;
  secrets: Record<string, unknown>;
}

export interface MailProvider {
  id: "cwcloud" | "brevo" | "sendgrid" | "smtp";
  name: string;
  configured: boolean;
  /** The one which sends */
  active: boolean;
  secret_set: boolean;
  /** Address of the API, for the ones which have one */
  url: string;
  default_url: string;
  /** For smtp */
  host: string;
  port: number;
  username: string;
  security: "starttls" | "tls" | "none";
  insecure: boolean;
}

export interface MailFailure {
  error: string;
  failed_at: string;
}

export interface MailSettings {
  /** The provider which sends, blank without any */
  active: string;
  providers: MailProvider[];
  from_email: string;
  from_name: string;
  reply_to: string;
  /** The sender without from_email */
  default_from: string;
  email_confirmation_setting: "off" | "soft" | "hard";
  signup_role: "default" | "external_reporter";
  /** E-mails which wait */
  waiting: number;
  /** E-mails which gave up */
  failed: number;
  failures: MailFailure[];
}

export interface MailTest {
  sent: boolean;
  provider: string;
  to: string;
}

export interface Confirmation {
  kind: "confirm" | "email";
  email: string;
}

export interface NotificationSettings {
  level: "disabled" | "participating" | "watch" | "global" | "mention" | "custom";
  /** Only in the general settings */
  notification_email: string;
  /** The addresses which can be chosen, only in the general settings */
  emails: string[];
  /** Only in the general settings */
  notified_of_own_activity: boolean;
  /** Only for the level custom */
  events: Record<string, unknown>;
}

export interface NotificationException {
  kind: "group" | "project";
  id: number;
  name: string;
  path: string;
  level: "disabled" | "participating" | "watch" | "mention" | "custom";
}

export interface IP {
  ip: string;
  banned: boolean;
  ban: IPBan | null;
  geo: IPGeo | null;
  /** First visit */
  created_at: string;
  last_seen_at: string;
  /** The accounts seen behind it */
  users: IPUser[];
}

export interface IPBan {
  reason: string;
  by: string;
  at: string;
}

export interface IPGeo {
  country: string;
  country_code: string;
  region: string;
  city: string;
  timezone: string;
  org: string;
  isp: string;
  asn: string;
  source: string;
}

export interface IPUser {
  id: number;
  username: string;
  name: string;
  is_admin: boolean;
  /** Number of days it was seen */
  days: number;
  last_seen_at: string;
}

export interface IPStats {
  total: number;
  banned: number;
  seen_today: number;
  new_today: number;
}

export interface AuditEvent {
  id: number;
  /** Method and route, or git push */
  action: string;
  /** What the route does */
  summary: string;
  /** Nobody when the request was anonymous, or when the account was deleted */
  user: User | null;
  /** Name of the account at that time */
  username: string;
  /** The account an administrator acted for (sudo) */
  as: string;
  /** session, token, job, password, ssh or a sign-in provider */
  via: string;
  /** Project, group, account or address */
  target: string;
  ip: string;
  geo: IPGeo | null;
  path: string;
  status: number;
  /** Names of the parameters, without their values */
  fields: string[];
  details: Record<string, unknown>;
  /** Correlation id */
  cid: string;
  ms: number;
  created_at: string;
}

export interface Backup {
  id: number;
  status: "running" | "success" | "failed";
  /** Its file, on the machine of the API or in the object storage (s3://bucket/...) */
  path: string;
  /** In bytes, once it's done */
  size: number | null;
  error: string | null;
  /** Who asked for it */
  user_id: number | null;
  created_at: string;
  finished_at: string | null;
  /** When a later backup deleted its file */
  deleted_at: string | null;
}

export interface Remote {
  id: number;
  name: string;
  url: string;
  /** Only this group, empty for all that the token sees */
  group: string;
  verify_tls: boolean;
  send_mails: boolean;
  created_at: string;
  updated_at: string;
  /** Branches and tags changed on both sides since the last import */
  conflicts: number;
  last_import: RemoteImport | null;
}

export interface RemoteConflict {
  id: number;
  /** Its id, path_with_namespace and web_url */
  project: Record<string, unknown>;
  kind: "branch" | "tag" | "wiki";
  name: string;
  here: RemoteSide;
  there: RemoteSide;
  /** The side of the last commit */
  most_recent: "here" | "there";
  /** The open one which brings the other version: its iid and web_url */
  merge_request: Record<string, unknown> | null;
}

export interface RemoteSide {
  sha: string;
  /** Commits which the other side doesn't have */
  commits: number;
  /** Its last commit */
  title: string | null;
  author_name: string | null;
  committed_date: string | null;
}

export interface RemoteImport {
  id: number;
  status: "running" | "success" | "failed" | "stopped";
  /** Whether the token is an administrator's: it gives the accounts */
  admin: boolean;
  /** What is being copied */
  current: string;
  /** By kind (users, groups, projects, boards, issues, merge_requests, releases): total, done, created, updated, failed */
  steps: Record<string, unknown>;
  /** What couldn't be copied. The next import tries it again */
  problems: string[];
  /** Why it failed */
  error: string | null;
  /** Who asked for it */
  user_id: number | null;
  created_at: string;
  finished_at: string | null;
}

export interface Storage {
  files: StorageFiles[];
  /** The last one */
  move: FileMove | null;
}

export interface StorageFiles {
  /** The artifacts have the logs of the finished jobs */
  name: "uploads" | "lfs_objects" | "artifacts" | "backups";
  /** Where the new files go */
  new_files: string;
  disk_files: number;
  /** In bytes */
  disk_size: number;
  bucket_files: number;
  /** In bytes */
  bucket_size: number;
}

export interface FileMove {
  id: number;
  status: "running" | "success" | "failed";
  /** Files which are at their new place */
  moved: number;
  /** Their size */
  bytes: number;
  /** Files of the database which weren't found */
  missing: number;
  /** Files which couldn't be moved: another move takes them again */
  failed: number;
  error: string | null;
  /** Who asked for it */
  user_id: number | null;
  created_at: string;
  finished_at: string | null;
}

export interface ScionChange {
  /** The same for all the revisions of the change */
  change_id: string;
  /** Last revision */
  changeset_id: string;
  /** Its commit in the git repository */
  commit_id: string;
  title: string;
  message: string;
  author_name: string;
  /** How many times it was sent */
  revisions: number;
  files_count: number;
  created_at: string;
  web_url: string;
}

export interface ScionBranch {
  branch: string;
  commit_id: string;
}

export interface Conversion {
  /** The type now */
  repository_type: "git" | "scion";
  /** The type of the conversion which is running, or of the next one */
  target: "git" | "scion";
  /** The last conversion */
  status: "none" | "running" | "success" | "failed";
  /** Why it failed */
  error: string | null;
  /** Commits to convert, towards scion */
  total: number;
  /** Commits already converted */
  done: number;
  started_at: string | null;
  finished_at: string | null;
  /** Why it can't be converted */
  blocked: string | null;
  /** The branches whose name scion doesn't have: they could only be read */
  read_only_branches: string[];
  /** The changes on no branch, which would get theirs in git */
  waiting_changes: number;
}

export interface ProjectImport {
  /** The project */
  id: number;
  name: string;
  path: string;
  path_with_namespace: string;
  description: string | null;
  created_at: string;
  /** git, or nothing for a fork and a project which wasn't imported */
  import_type: string | null;
  /** The repository can't be changed while it's started */
  import_status: "none" | "started" | "finished" | "failed";
  /** Why it failed, or what couldn't be done after it */
  import_error: string | null;
  /** Commits to convert, for a scion project */
  total: number;
  /** Commits already converted */
  done: number;
  started_at: string | null;
  finished_at: string | null;
}

export interface ScionToken {
  token: string;
  endpoint: string;
  principal: string;
  can_write: boolean;
  expires_at: string;
}

export interface ScionDevice {
  device_code: string;
  user_code: string;
  verification_uri: string;
  expires_in: number;
  interval: number;
}

export interface BumpRule {
  /** Identifier */
  id: number;
  /** Name */
  name: string;
  enabled: boolean;
  /** Protected branch, or a pattern with *. Empty when the rule follows a tag */
  branch: string;
  /** Protected tag, or a pattern with *, whose name is the version (1.2.3 or v1.2.3). Empty when the rule follows a branch */
  protected_tag: string;
  /** The file which has the version, for a branch */
  version_file: string;
  /** Written before the version */
  prefix: string;
  /** The protocol of the repository to change */
  protocol: "git" | "scion";
  /** Repository to change. $$CREDS stands for the credentials */
  git: string;
  /** The CI/CD variable which has the credentials, as USERNAME:PASSWORD */
  variable: string;
  /** The branches to change there, the default one when it's empty */
  target_branches: string[];
  /** The YAML file which has the tags */
  file: string;
  /** The keys which get the version. image.tag is the key tag of image */
  tags: string[];
  /** {source, target, keep}: the folders to copy. With keep, a file which is already there never changes */
  folders: Record<string, unknown>[];
  /** running, success, unchanged or failed */
  last_status: string | null;
  last_version: string | null;
  /** The commit made in the other repository, or the ones of its branches: a, b */
  last_commit: string | null;
  /** Why it failed */
  last_error: string | null;
  /** The branch or the tag it read */
  last_ref: string | null;
  /** The commit it read */
  last_sha: string | null;
  /** The green pipeline, null when the commit had none */
  last_pipeline_id: number | null;
  last_at: string | null;
  created_at: string;
  updated_at: string;
}

export interface BumpRuleExport {
  kind: string;
  /** The rules, without their identifier nor their last bump */
  bump_rules: Record<string, unknown>[];
}

export interface BumpRuleBranches {
  /** Their names */
  branches: string[];
  /** The one which is bumped when the rule doesn't name any branch */
  default_branch: string;
  /** Only the protected branches are listed. False when the server doesn't tell which they are: all are listed */
  protected: boolean;
}

export interface BumpRuleImport {
  /** The names of the new rules */
  created: string[];
  /** The names of the ones which were already there */
  replaced: string[];
  /** {index, name, error} */
  errors: Record<string, unknown>[];
}

export interface MirrorRule {
  /** Identifier */
  id: number;
  enabled: boolean;
  /** Protected branch to push, or a pattern with * */
  branch: string;
  /** The protocol of the repository to push to */
  protocol: "git" | "scion";
  /** Repository to push to. $$CREDS stands for the credentials */
  git: string;
  /** The CI/CD variable which has the credentials, as USERNAME:PASSWORD */
  variable: string;
  /** The branches to push to, the one which has the same name when it's empty */
  target_branches: string[];
  /** running, success, unchanged or failed */
  last_status: string | null;
  /** Why it failed */
  last_error: string | null;
  /** The branch it read */
  last_ref: string | null;
  /** The commit it pushed */
  last_sha: string | null;
  /** The green pipeline, null when the commit had none */
  last_pipeline_id: number | null;
  last_at: string | null;
  created_at: string;
  updated_at: string;
}

export interface MirrorRuleExport {
  kind: string;
  /** The rules, without their identifier nor their last mirror */
  mirror_rules: Record<string, unknown>[];
}

export interface MirrorRuleImport {
  /** The repositories of the new rules */
  created: string[];
  /** The ones which had a rule already */
  replaced: string[];
  /** {index, name, error} */
  errors: Record<string, unknown>[];
}
