import type { languages } from "monaco-editor/editor/editor.api";

interface Language {
  id: string;
  /** Its name on screen. */
  label?: string;
  /** The names of its files, in lower case. */
  names: RegExp;
  /** Only for the languages which Monaco doesn't have. */
  rules?: languages.IMonarchLanguage;
  comments?: languages.CommentRule;
}

// JavaScript and TypeScript with the tags of JSX, which Monaco doesn't color.
const jsx = (typescript: languages.IMonarchLanguage): languages.IMonarchLanguage => ({
  ...typescript,
  tokenizer: {
    ...typescript.tokenizer,
    common: [
      // useState<string>, Map<K, V>: not a tag.
      [/[a-zA-Z_$][\w$]*(?=<[^/\s])/, { cases: { "@keywords": "keyword", "@default": { token: "identifier", next: "@generic" } } }],
      [/(<\/?)([a-zA-Z][\w.:-]*)(?=[\s/>]|$)(?!\s+extends\b)/, ["delimiter.html", { token: "tag", next: "@tag" }]],
      [/<\/?>/, "delimiter.html"],
      ...typescript.tokenizer.common,
    ],
    generic: [[/</, "delimiter", "@pop"]],
    tag: [
      [/\/?>/, "delimiter.html", "@pop"],
      [/[a-zA-Z_][\w:.-]*/, "attribute.name"],
      [/"[^"]*"|'[^']*'/, "attribute.value"],
      [/["'][^"']*$/, "attribute.value"],
      [/\{/, "delimiter.bracket", "@bracketCounting"],
      { include: "@whitespace" },
      [/=/, "delimiter"],
    ],
  },
});

interface Simple {
  words: string;
  line?: string;
  block?: [string, string];
  quotes?: string;
  /** What comes before the other rules. */
  first?: languages.IMonarchLanguageRule[];
}

const plain = (text: string) => text.replace(/[.*+?^${}()|[\]\\/]/g, "\\$&");

/** The colors of a language with words, comments, texts and numbers. */
const simple = ({ words, line, block, quotes = "\"'", first = [] }: Simple): Pick<Language, "rules" | "comments"> => ({
  comments: { lineComment: line, blockComment: block },
  rules: {
    words: words.split(" "),
    tokenizer: {
      root: [
        ...first,
        ...(line ? [[new RegExp(`${plain(line)}.*$`), "comment"] as languages.IMonarchLanguageRule] : []),
        ...(block ? [[new RegExp(plain(block[0])), "comment", "@block"] as languages.IMonarchLanguageRule] : []),
        [/@[a-zA-Z_][\w.]*/, "annotation"],
        [/[A-Z][\w']*/, { cases: { "@words": "keyword", "@default": "type" } }],
        [/[a-zA-Z_][\w'!?-]*/, { cases: { "@words": "keyword", "@default": "identifier" } }],
        [/\d[\w.]*/, "number"],
        ...[...quotes].map((q): languages.IMonarchLanguageRule => [new RegExp(`${q}(?:[^${q}\\\\]|\\\\.)*(?:${q}|$)`), "string"]),
        [/[{}()[\]]/, "@brackets"],
        [/[=<>!~?:&|+\-*/^%.,;$]+/, "delimiter"],
      ],
      ...(block && { block: [[new RegExp(plain(block[1])), "comment", "@pop"], [/./, "comment"]] }),
    },
  },
});

const config = (first: languages.IMonarchLanguageRule[], line = "#") => simple({ words: "true false on off yes no null inf nan", line, first });

/** The languages made from the TypeScript of Monaco. */
export const withJsx = (typescript: languages.IMonarchLanguage): Language[] => [
  { id: "typescriptreact", names: /\.tsx$/, label: "TypeScript JSX", rules: jsx(typescript) },
  { id: "javascriptreact", names: /\.(js|jsx|mjs|cjs)$/, label: "JavaScript", rules: jsx(typescript) },
];

/** The names of files which Monaco doesn't know, and the languages it doesn't have. The first match wins. */
export const more: Language[] = [
  { id: "nginx", label: "Nginx", names: /^nginx.*\.conf(\.|$)|\.(nginx|vhost)$/, ...config([[/\$\w+/, "variable"], [/^\s*[a-z_]+/, "keyword"]]) },
  { id: "dockerfile", names: /^(docker|container)file(\.|$)|\.dockerfile$/ },
  { id: "go", names: /^go\.(mod|sum|work)$/ },
  { id: "shell", names: /^(\.(bash|zsh|ksh)\w*|\.profile|\.envrc|gradlew|mvnw|pkgbuild)$|\.(bash|zsh|ksh|fish|bats)$/ },
  { id: "ini", names: /^\.env(\.|$)|^\.(npmrc|editorconfig|gitconfig|gitmodules)$|\.(conf|cfg|env|service|timer|socket|desktop|cnf)$/ },
  { id: "json", names: /^(composer|flake)\.lock$|^\.(babelrc|eslintrc|prettierrc|swcrc)$|\.(jsonc|json5|jsonl|geojson|webmanifest|ipynb|tfstate|tfstate\.backup|map)$/ },
  { id: "yaml", names: /^(\.clang-format|\.clang-tidy|pnpm-lock\.yaml|pubspec\.lock)$/ },
  { id: "ruby", names: /^(gemfile|gemfile\.lock|podfile|vagrantfile|fastfile|brewfile|dangerfile|guardfile|capfile)$|\.(ru|rake|gemspec|podspec)$/ },
  { id: "python", names: /^(tiltfile|sconstruct|build\.bazel|workspace\.bazel)$|\.(bzl|star|pyi|pyx)$/ },
  { id: "html", names: /\.(vue|svelte|astro|gohtml|ejs|eta)$/ },
  { id: "xml", names: /\.(svg|plist|csproj|fsproj|vbproj|props|targets|xsd|xsl|xslt|rss|wsdl|resx|storyboard|xib|jrxml)$/ },
  { id: "sql", names: /\.(psql|pgsql|ddl|dml)$/ },
  { id: "hcl", names: /\.(tf|tfvars|hcl|nomad|tofu)$/ },
  { id: "cpp", names: /\.(ino|cu|cuh|metal|glsl|vert|frag|comp|hlsl)$/ },
  { id: "toml", label: "TOML", names: /^(cargo|poetry|uv|pdm|gopkg)\.lock$|^pipfile$|\.toml$/, ...config([[/^\s*\[\[?[^\]]*\]\]?/, "type"], [/"""/, "string", "@text"], [/^\s*[\w."'-]+(?=\s*=)/, "attribute.name"], [/\d{4}-\d\d-\d\d[\dT:.Z+-]*/, "number"]]) },
  { id: "makefile", label: "Makefile", names: /^(gnu)?makefile(\.|$)|^justfile$|\.(mk|mak|just)$/, ...simple({ words: "ifeq ifneq ifdef ifndef else endif include define endef export unexport override vpath if then fi do done for in echo", line: "#", first: [[/^\.[A-Z_]+(?=\s*:)/, "keyword"], [/^[^\s:#=]+(?=\s*::?(?!=))/, "type"], [/\$[({][^)}]*[)}]|\$[@<^+?*%$]|\$\$?\w+/, "variable"], [/^\s*[\w.-]+(?=\s*[:+?]?=)/, "attribute.name"]] }) },
  { id: "diff", label: "Diff", names: /\.(diff|patch|rej)$/, rules: { tokenizer: { root: [[/^(diff|index|---|\+\+\+|new file|deleted file|similarity|rename).*$/, "keyword"], [/^@@.*$/, "type"], [/^\+.*$/, "string"], [/^-.*$/, "variable"], [/.+/, ""]] } } },
  { id: "ignore", label: "Ignore", names: /^\.\w*ignore$|^codeowners$|^\.gitattributes$/, ...config([[/^\s*!/, "keyword"], [/[*?]+/, "keyword"], [/@[\w./-]+/, "variable"]]) },
  { id: "groovy", label: "Groovy", names: /^jenkinsfile(\.|$)|\.(groovy|gradle|gvy)$/, ...simple({ words: "abstract as assert boolean break byte case catch char class continue def default do double else enum extends false final finally float for if implements import in instanceof int interface long native new null package pipeline private protected public return short stage stages static steps super switch synchronized this throw throws trait transient true try void volatile while", line: "//", block: ["/*", "*/"] }) },
  { id: "cmake", label: "CMake", names: /^cmakelists\.txt$|\.cmake$/, ...simple({ words: "if elseif else endif foreach endforeach while endwhile function endfunction macro endmacro return set unset project include option message find_package add_executable add_library add_subdirectory target_link_libraries target_include_directories target_compile_options install ON OFF TRUE FALSE", line: "#", first: [[/\$\{[^}]*\}/, "variable"]] }) },
  { id: "properties", label: "Properties", names: /\.properties$/, ...config([[/^\s*!.*$/, "comment"], [/^\s*[^\s=:#]+(?=\s*[=:])/, "attribute.name"], [/\$\{[^}]*\}/, "variable"]]) },
  { id: "haskell", label: "Haskell", names: /\.(hs|lhs|elm|purs|cabal)$/, ...simple({ words: "as case class data default deriving do else foreign hiding if import in infix infixl infixr instance let module newtype of qualified then type where forall", line: "--", block: ["{-", "-}"], quotes: "\"" }) },
  { id: "ocaml", label: "OCaml", names: /\.(ml|mli|mll|mly)$/, ...simple({ words: "and as assert begin class constraint do done downto else end exception external false for fun function functor if in include inherit initializer lazy let match method module mutable new nonrec object of open or private rec sig struct then to true try type val virtual when while with", block: ["(*", "*)"], quotes: "\"" }) },
  { id: "erlang", label: "Erlang", names: /^rebar\.config$|\.(erl|hrl|escript)$/, ...simple({ words: "after and andalso band begin bnot bor bsl bsr bxor case catch cond div end fun if let not of or orelse receive rem try when xor true false", line: "%", first: [[/^-\w+/, "keyword"]] }) },
  { id: "zig", label: "Zig", names: /\.(zig|zon)$/, ...simple({ words: "addrspace align allowzero and anyframe anytype asm async await break callconv catch comptime const continue defer else enum errdefer error export extern fn for if inline noalias noinline nosuspend opaque or orelse packed pub resume return linksection struct suspend switch test threadlocal try union unreachable usingnamespace var volatile while true false null undefined", line: "//" }) },
  { id: "nix", label: "Nix", names: /\.nix$/, ...simple({ words: "assert else if in inherit let or rec then with true false null import builtins", line: "#", block: ["/*", "*/"], quotes: "\"", first: [[/''/, "string", "@lines"], [/[\w-]+(?=\s*=)/, "attribute.name"]] }) },
  { id: "nim", label: "Nim", names: /\.(nim|nims|nimble)$/, ...simple({ words: "addr and as asm bind block break case cast concept const continue converter defer discard distinct div do elif else end enum except export finally for from func if import in include interface is isnot iterator let macro method mixin mod nil not notin object of or out proc ptr raise ref return shl shr static template try tuple type using var when while xor yield true false", line: "#" }) },
  { id: "crystal", label: "Crystal", names: /\.cr$/, ...simple({ words: "abstract alias as begin break case class def do else elsif end ensure enum extend false for fun if in include lib macro module next nil of out private protected require rescue return select self struct super then true type union unless until when while with yield", line: "#" }) },
  { id: "awk", label: "Awk", names: /\.(awk|gawk)$/, ...simple({ words: "BEGIN END function if else while for do break continue return delete exit next in print printf getline", line: "#", quotes: "\"", first: [[/\$\w+/, "variable"]] }) },
  { id: "latex", label: "LaTeX", names: /\.(tex|sty|bib)$/, ...simple({ words: "", line: "%", quotes: "", first: [[/\\([a-zA-Z@]+|.)/, "keyword"], [/\$[^$]*\$/, "string"]] }) },
  { id: "vim", label: "Vim script", names: /^\.?(g?vimrc)$|\.vim$/, ...simple({ words: "augroup autocmd call command colorscheme echo else elseif endfor endfunction endif endwhile execute filetype for function highlight if let map nmap nnoremap noremap inoremap vnoremap plugin return set setlocal source syntax while", quotes: "'", first: [[/^\s*".*$/, "comment"], [/[gbslavw]:\w+/, "variable"]] }) },
  { id: "gherkin", label: "Gherkin", names: /\.feature$/, ...simple({ words: "", line: "#", first: [[/^\s*(Feature|Background|Scenario Outline|Scenario|Examples|Rule)(?=:)/, "keyword"], [/^\s*(Given|When|Then|And|But|\*)(?=\s)/, "type"], [/<[^>]*>/, "variable"]] }) },
  { id: "assembly", label: "Assembly", names: /\.(asm|s|nasm)$/, ...simple({ words: "mov push pop call ret jmp je jne add sub mul div lea cmp test xor and or not shl shr int syscall ldr str bl section global extern db dw dd dq", line: ";", first: [[/^\s*[\w.$]+:/, "type"], [/%\w+|\b[re]?[abcd]x\b/, "variable"], [/^\s*\.\w+/, "keyword"], [/#.*$/, "comment"]] }) },
  { id: "fortran", label: "Fortran", names: /\.(f|for|f77|f90|f95|f03|f08)$/, ...simple({ words: "allocate allocatable call case character complex contains deallocate default dimension do else elseif end enddo endif exit function if implicit in inout integer intent interface logical module none only out parameter pointer print procedure program public private read real result return select stop subroutine then type use where while write", line: "!" }) },
  { id: "dlang", label: "D", names: /\.d$/, ...simple({ words: "abstract alias assert auto bool break byte case cast catch char class const continue default delegate do double else enum extern false final finally float for foreach function if immutable import in int interface is long mixin module new null out override package private protected public pure ref return short static string struct super switch template this throw true try uint ulong union void while with", line: "//", block: ["/*", "*/"], quotes: "\"'`" }) },
];
for (const [id, state, end] of [["toml", "text", /"""/], ["nix", "lines", /''/]] as const) more.find((x) => x.id === id)!.rules!.tokenizer[state] = [[end, "string", "@pop"], [/./, "string"]];
