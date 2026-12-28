import sprite from "@gitlab/svgs/dist/file_icons/file_icons.svg?url";
import map from "@gitlab/svgs/src/file_icon_map";
import { FiFolder, FiLink } from "react-icons/fi";

// What GitLab doesn't recognize, or shows as any YAML, although it has a picture for it.
const more: [RegExp, string][] = [[/^\.gitness-ci\.ya?ml$/, "gitlab"], [/^(dockerfile|containerfile)(\.|$)|\.dockerfile$/i, "docker"], [/^go\.(mod|sum|work)$/, "go"], [/^Jenkinsfile/, "jenkins"], [/^(Gemfile|Rakefile)$/, "ruby"],
  [/^(gnu)?makefile|\.mk$|^justfile$/i, "console"], [/\.(bats|zsh|fish|ksh)$|^\.(bash|zsh)\w*$|^\.profile$|^gradlew$/, "console"], [/\.(diff|patch)$/, "git"], [/\.(tofu)$/, "opentofu"], [/^(CMakeLists\.txt)$/, "cmake"], [/\.(ipynb|pyi|pyx)$/, "python"], [/\.(avif|heic)$/, "image"], [/\.properties$|^\.env/, "settings"]];
// A template has the picture of what it makes.
const template = /\.(j2|tpl|tmpl|erb|example|sample|dist|template)$/;

/** The name of the picture of a file in the sprite of GitLab. */
const pictureOf = (name: string): string => {
  const known = more.find(([re]) => re.test(name));
  if (known) return known[1];
  const found = map.getIconForFile(name) || (template.test(name) && pictureOf(name.replace(template, "")));
  // The map is a plain object: a file can be called "constructor".
  return (typeof found === "string" && found) || "file";
};

/** The icon of a file or of a directory, as in GitLab. type and mode are the ones of the entries of a tree. */
export function FileIcon({ path, type = "blob", mode }: { path: string; type?: string; mode?: string }) {
  if (type === "tree") return <FiFolder className="file-icon" aria-hidden />;
  if (mode === "120000") return <FiLink className="file-icon" aria-hidden />;
  return <svg className="file-icon" aria-hidden="true"><use href={`${sprite}#${type === "commit" ? "folder-git" : pictureOf(path.split("/").pop()!)}`} /></svg>;
}
