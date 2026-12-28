// The modules which come without their types.
declare module "@gitlab/svgs/src/file_icon_map" {
  const map: { getIconForFile: (name?: string) => unknown };
  export default map;
}
declare module "monaco-editor/basic-languages/monaco.contribution";
declare module "monaco-editor/languages/definitions/typescript/typescript" {
  import type { languages } from "monaco-editor/editor/editor.api";
  export const language: languages.IMonarchLanguage;
  export const conf: languages.LanguageConfiguration;
}
