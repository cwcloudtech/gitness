import type { Project, RepositoryFile } from "../types";
import { enc } from "./api";
import type { Problem } from "./api";
import { useApi } from "./useApi";

/** The files read when the project doesn't name one, the first found being the one used. */
export const CI_FILES = [".gitness-ci.yml", ".gitlab-ci.yml"];

export interface CiFile {
  loading?: boolean;
  path?: string;
  file?: RepositoryFile;
  error?: Problem;
  external?: string | null;
}

/**
 * The CI/CD configuration file of a project on a branch: {loading, path, file, error}. `file` is missing when
 * it's to be written. `external` is the setting when the file is in another project or at an address.
 */
export function useCiFile(project: Project, ref?: string): CiFile {
  const set = project.ci_config_path;
  const external = /^https?:\/\/|@/.test(set || "") ? set : null;
  const names = external || project.empty_repo ? [] : set ? [set] : CI_FILES;
  const files = `/projects/${project.id}/repository/files/`;
  const first = useApi<RepositoryFile>(names[0] && files + enc(names[0]), { ref });
  const second = useApi<RepositoryFile>(names[1] && first.error?.status === 404 && files + enc(names[1]), { ref });
  if (external) return { external };
  const found = first.data || second.data;
  if (found) return { path: found.file_path, file: found };
  const error = [first.error, second.error].find((e) => e && e.status !== 404);
  return { loading: first.loading || second.loading, error, path: set || CI_FILES[0] };
}
