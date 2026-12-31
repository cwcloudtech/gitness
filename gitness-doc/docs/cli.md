---
title: "Command line for Gitness and GitLab"
sidebar_label: "Command line"
description: "Install and use gitness, a command line for Gitness and GitLab: projects, merge requests and pipelines from your terminal, an MCP server and an AI agent."
tags:
  - gitness
  - CLI
---

# Command line

`gitness`, the command line of gitness, with an MCP server and an AI agent. It uses the REST API v4 of GitLab, so it works with a GitLab too.

## Install

### Homebrew

First installation, on macOS or Linux:

```shell
brew tap gitness/gitness https://gitness.cwcloud.tech/oss/gitness.git
brew trust --formula gitness/gitness/gitness
brew install gitness
```

Upgrade:

```shell
brew update
brew upgrade gitness
```

### Archive

Choose your system in the name of the file: `linux_amd64`, `linux_arm64`, `linux_arm`, `linux_386`, `darwin_amd64` or `darwin_arm64`. For Windows, take `gitness_<version>_windows_amd64.zip` and put `gitness.exe` in your `PATH`. The versions are in the [releases](https://gitness.cwcloud.tech/oss/gitness/-/releases).

```shell
version="1.9.3"
curl -L "https://gitness.cwcloud.tech/oss/gitness/-/releases/v${version}/downloads/gitness_${version}_linux_amd64.tar.gz" -o gitness_cli.tar.gz
mkdir gitness_cli && tar -xf gitness_cli.tar.gz -C gitness_cli
sudo ./gitness_cli/install.sh
```

`install.sh` takes `--install-dir` and `--bin-dir`, and `--update` to replace an installed version.

### From the sources

```shell
cd gitness-cli
CGO_ENABLED=0 go build -ldflags "-X main.Version=1.9.3" -o gitness .
```

## Configure

```shell
gitness configure   # asks the address of the server and a personal access token, and the format of the results
gitness configure --url https://git.example.com --token glpat-...
gitness login   # checks them
```

The settings are in `~/.gitness/config` (`gitness configure ls`, `get`, `set`). The variable `GITNESS_<SETTING>` wins over the file: `GITNESS_URL`, `GITNESS_TOKEN`, `GITNESS_FORMAT` (the [format of the results](#formats)), `GITNESS_PROJECT`.

## The formats of the results {#formats}

| Format | What it shows |
| --- | --- |
| `pretty` (by default) | A list is a table, and an object is a list of fields |
| `raw`, or `tabs` | A line of titles, then a line for each object, with a tab between the fields: for `cut`, `awk` or a spreadsheet |
| `json` | The whole objects, for `jq` |
| `yaml` | The whole objects too |

```
$ gitness issue ls
+-----+--------------------------+--------+-----------+-----------+-----------+--------+
| IID |          TITLE           | STATE  |  LABELS   | ASSIGNEES | MILESTONE | AUTHOR |
+-----+--------------------------+--------+-----------+-----------+-----------+--------+
|  12 | The total is wrong       | opened | bug       | ada       |           | ann    |
|   7 | Crash with an empty cart | opened | bug, todo | ada       | 1.4       | ann    |
+-----+--------------------------+--------+-----------+-----------+-----------+--------+
```

`gitness configure` asks the default one, and `--output` (`-o`) takes another one for a command:

```shell
gitness configure set format yaml
gitness issue ls -o json
gitness issue ls -o raw | cut -f 1,2
```

In a small terminal, the table leaves out its last columns, and says which ones. A long text is cut after four lines, except in the comments. The other formats never cut anything.

Before version 1.15.12, `pretty` showed a list with a line for each field. `-o table`, without borders, still works.

## The interface in the terminal {#tui}

`gitness tui` opens an interface in the terminal, to go through the groups and the projects as in k9s, with the function keys of Midnight Commander.

```shell
gitness tui              # the project of the current git repository, else all your projects
gitness tui team/demo
```

- `0` to `9` go in a group, as in a namespace of k9s: the number of each one is at the top. `:projects team/tools` goes in any other one, and `:groups` shows them all.
- `Enter` opens a line: a project, then its files, its commits, its contributors, its branches, its merge requests, its issues, its pipelines, its jobs and their logs. `Esc` goes back, and `d` shows the details.
- On a contributor, `Enter` shows their commits. On a file, `c` shows its history.
- `e` on a file opens it in `$VISUAL` or `$EDITOR`, then asks the message and the branch of the commit. A branch which doesn't exist is created. If the commit is refused, your text is kept, and its path is shown.
- `/` filters the lines, and `Enter` then searches on the server.
- `:` opens a view, or any other command of `gitness` from a few of its letters: it asks its arguments, with the project already filled.
- `?` gives all the keys. Whatever changes something is asked first.
- The secrets are hidden, also in what the commands print: `x` shows them, for a new token which is given only once.

With the token of an administrator, it shows all the groups and the projects of the server, all the runners and the users. With any other one, it shows yours, and `a` shows all those that you can see.

Since version 1.15.14, it also works in the browser, in the [Web cli](#web-cli) and in the [terminal of the Web IDE](./web-ide.md#terminal), on the project of the page:

- `e` opens the file in an editor of the page. `Ctrl`/`⌘` + `s` saves it, then the message and the branch of the commit are asked. If you close the editor without saving, edit the file again to find your text.
- A click on a line chooses it, a second one opens it, and the wheel moves in the list.
- All the keys go to the interface, `Esc` too: `F10` or `Ctrl` + `c` leaves it, and gives the terminal back.

## In the browser {#web-cli}

**Web cli** in the side bar opens a terminal with this command line, with nothing to install nor to configure. It's just above *Admin area*, and in the search (`Ctrl`/`⌘` + `k`).

Since version 1.15.5, it has all the tools of the [terminal of the Web IDE](./web-ide.md#terminal): `git`, `ls`, `cat`, `find`, `grep`, `sed`, `awk`, [`python`](./web-ide.md#python)… `help` lists them. It all runs in your browser, with [no machine in the cloud](./web-ide.md#no-cloud-machine).

![The Web cli on a project, with Python, git and gitness](/img/screenshots/en/web-cli.webp)

```shell
grep -rn "total" src
sed -i 's/n \* 2/n * 3/' src/main.go
git switch -c fix
git commit -am "Triple the total"
gitness mr create --source-branch fix --title "Triple the total"
```

- **From the page of a project**, it opens on its files, on the default branch: `git switch` takes another one. `git commit` sends the changes to the server. The ones you don't commit stay in your browser, for each branch: they are also in the [Web IDE](./web-ide.md). `gitness` works on this project, whose name is in the title. `--project` takes another one.
- **Elsewhere**, it opens on an empty folder, for `gitness`, `python` and the tubes. Its files go away when you close the window, and there is no `git`.
- You are already signed in: Gitness makes an access token with your rights, named `web-cli-` and 6 characters. It's valid for 2 hours, and it's revoked as soon as you close the window or the page.
- `Tab` completes, the arrows go through the history, `Ctrl` + `c` stops a command, and `Esc` closes the window, except in [`gitness tui`](#tui).
- The browser only downloads `gitness`, `awk` and `python` [when you first use them](./web-ide.md#what-it-downloads).

It doesn't see the files of your machine. `gitness configure`, `gitness scion` and `gitness ai` aren't for it.

## Use

```shell
gitness project create demo --group team --readme
gitness project clone team/demo && cd demo

gitness issue create --title "It's broken" --labels bug --assignees ada
gitness mr create --draft                 # from the current branch
gitness commit ls --author Alice --every-branch   # in the project
gitness commit count main                # how many commits it has
gitness commit contributors               # the biggest first
gitness mr checkout 12
gitness mr merge 12 --squash

gitness pipeline run --variable DEBUG=1
gitness pipeline watch                    # fails if the pipeline does
gitness job log 345 --follow
gitness job artifacts 345

gitness variable create --key TOKEN --value ... --masked --protected
gitness bump-rule ls                      # the GitOps bump rules
gitness mirror-rule ls                    # the mirror rules
gitness skill sync                        # the skills of the AI agents
gitness registry ls                       # the images and the charts
gitness package ls --type npm
gitness issue ls --all -o json | jq '.[].title'
gitness api /projects/{project}/languages # any other route
```

For the [scion projects](./scion.md), `gitness scion` is a whole client: `clone` (whole, or [only some folders](./scion.md#get-only-some-folders)), `commit`, `amend`, `rebase`, `land`, `mr`…

In a clone, the project is the one of `origin`; elsewhere, `--project group/name`. The commands: `project`, `group`, `issue`, `label`, `board`, `milestone`, `epic`, `mr`, `branch`, `commit`, `tag`, `release`, `package`, `registry`, `store`, `pages`, `pipeline`, `job`, `variable`, `skill`, `runner`, `schedule`, `webhook`, `integration`, `user`, `token`, `application` and `api`. `--help` has the rest.

What needs an administrator is apart, under `gitness admin`: `user`, `token`, `runner`, `variable`, `webhook`, `integration`, `settings`, `ip`, `audit`, `backup`, `storage`, `application`, `vault`, `infrastructure`, `appearance` and `metrics`.

```shell
gitness admin user ls --blocked
gitness admin user approve 12
gitness admin user memberships 12
gitness admin user update 12 --instance-role external_reporter
gitness admin user reset-mfa 12
gitness admin runner ls --all
gitness admin runner create --description shared --run-untagged
gitness admin settings update --signup-enabled=false --require-mfa
gitness admin backup create
gitness admin storage show
gitness admin remote import 1
gitness project update my-group/my-project --logo logo.png
gitness admin appearance update --theme blue --logo-file logo.svg --custom-css-file acme.css
gitness admin metrics ls --search http --label status=500
```

### Settings of the cache

`gitness scion` [downloads the files of the scion projects only once](./scion.md#download-the-files-only-once) for each machine:

| Setting | Default | |
| --- | --- | --- |
| `scion_local_cache_mb` | `2048` | The size of the cache, in megabytes. `0`: no cache |
| `scion_local_cache_path` | the folder of the caches of your user, then `gitness/scion` | `~/Library/Caches` on macOS, `~/.cache` on Linux, `%LocalAppData%` on Windows |

As the others, they go in the environment (`GITNESS_SCION_LOCAL_CACHE_MB`) or in `gitness configure set`.

## AI

```shell
export GITNESS_ANTHROPIC_API_KEY=...
gitness ai agent --provider anthropic -p "Which pipelines failed today, and why?"
gitness ai agent -i          # a conversation
gitness ai web-agent         # the same over HTTP, on 127.0.0.1:8081
gitness ai mcp               # the MCP server, on http://127.0.0.1:8080/mcp
gitness ai mcp --stdio       # the same for a client that starts it
```

The agent runs the commands with your token, and what they answer goes to the AI provider. It asks before each change:

* in a terminal, `y` accepts it. In a script the changes are refused, unless `--yes` is given;
* the web agent ends its answer with the change to do, and does it when the next message is `yes`;
* in a comment (`!gitness <question>`), it never changes anything but posts its answer.

The MCP server runs what its client asks for: each tool says if it only reads (`readOnlyHint`) or destroys (`destructiveHint`), and the client asks. The names of the administration tools start with `admin_`, the others with `gitness_`: the former are only offered, to the MCP clients and to the agent, with the token of an administrator.

| Setting | Default | |
| --- | --- | --- |
| `default_ai_provider` | `openai` | `openai`, `openrouter`, `google`, `deepseek`, `anthropic`, `mistral`, `cwcloud`, `litellm` or `litellm-oidc-pkjwt` |
| `default_ai_model` | that of the provider | |
| `<provider>_api_key`, `<provider>_base_url` | , the public address | `gemini_...` for google |
| `litellm_standard`, `litellm_base_url`, `litellm_api_key`, `litellm_model` | `openai` | A gateway with the API of `openai` or of `anthropic` |
| `litellm_oidc_pkjwt_standard`, `_base_url`, `_token_url`, `_credentials_b64`, `_client_id`, `_key_id`, `_p12_password`, `_scopes` | `openai` | The same with an OIDC token, got with a signed JWT. Without a token URL, the JWT itself is sent |
| `cli_ai_api_key` | | The key that the web agent and the MCP server ask for, in `X-Api-Key` or as a Bearer |
| `cors_enabled`, `cors_allowed_origins` | `false`, `["*"]` | For the web pages |
| `web_agent_name` | `gitness` | The name to call in a comment |
| `webhook_secret` | | The secret token of the webhook of the comments |

`AI_PROVIDER_ADDITIONAL_HEADERS`, a JSON object, adds headers to the requests to the provider.

The web agent takes `POST /` with `{"message": "..."}` or `{"messages": [{"role": "user", "message": "..."}]}`, and answers `{"status": "ok", "message": "...", "usage": {...}}`. For the comments, add a webhook on `http://<web agent>/gitlab` with the comment events and a secret token. Whoever can comment asks with the token of the agent: give it one that only reads the projects concerned.
