interface ImportMetaEnv {
  /** Where the files of Pyodide are, and what they are: see tools/python-files.ts. */
  readonly PYTHON_FILES: string;
  readonly PYTHON_INFO: { abi_version: string; arch: string; platform: string; python: string };
}
