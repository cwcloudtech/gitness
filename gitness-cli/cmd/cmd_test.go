package cmd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitness-cli/cmd/ai/mcp"

	"github.com/spf13/cobra"
)

// server answers the routes ("GET /projects/1": body, without /api/v4) and keeps the requests.
func server(t *testing.T, routes map[string]string) *[]string {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen = append(seen, strings.TrimSpace(r.Method+" "+strings.TrimPrefix(r.URL.RequestURI(), "/api/v4")+" "+string(b)))
		body, ok := routes[r.Method+" "+strings.TrimPrefix(r.URL.EscapedPath(), "/api/v4")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			body = `{"message":"404 Not Found"}`
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GITNESS_URL", srv.URL)
	t.Setenv("GITNESS_TOKEN", "t")
	t.Setenv("GITNESS_PROJECT", "")
	return &seen
}

func run(args ...string) (string, error) {
	root := New("test")
	var out bytes.Buffer
	root.SetArgs(args)
	root.SetOut(&out)
	root.SetErr(&out)
	err := root.Execute()
	return out.String(), err
}

// The format is the one of --output, else the setting, and a wrong one is refused before any request.
func TestFormats(t *testing.T) {
	seen := server(t, map[string]string{"GET /projects/1/labels": `[{"id":3,"name":"bug"}]`, "DELETE /projects/1/labels/bug": ""})
	for _, c := range []struct{ env, args, want string }{
		{"", "label ls -p 1", "| ID | NAME |"},
		{"yaml", "label ls -p 1", "- id: 3\n  name: bug\n"},
		{"yaml", "label ls -p 1 -o tabs", "ID\tName\t"},
		{"yaml", "label ls -p 1 -o json", `"id": 3`},
		{"yaml", "api /projects/1/labels", "- id: 3\n"},
		{"raw", "api /projects/1/labels", `"id": 3`},
	} {
		t.Setenv("GITNESS_FORMAT", c.env)
		if out, err := run(strings.Fields(c.args)...); err != nil || !strings.Contains(out, c.want) {
			t.Errorf("%s with %q: %v\n%s", c.args, c.env, err, out)
		}
	}
	t.Setenv("GITNESS_FORMAT", "")
	n := len(*seen)
	if _, err := run("label", "delete", "-p", "1", "bug", "-o", "xml"); err == nil || len(*seen) != n {
		t.Errorf("%v %v", err, (*seen)[n:])
	}
	if _, err := run("configure", "set", "format", "xml"); err == nil {
		t.Error("the setting takes any format")
	}
	if _, err := run("configure", "--format", "tabs"); err != nil {
		t.Fatal(err)
	}
	if out, err := run("configure", "get", "format"); err != nil || out != "raw\n" {
		t.Errorf("%q %v", out, err)
	}
}

// The requests that the commands send.
func TestRequests(t *testing.T) {
	for _, c := range []struct {
		args, want string
	}{
		{"issue ls -p a/b --labels bug,x --per-page 5", "GET /projects/a%2Fb/issues?labels=bug%2Cx&page=1&per_page=5"},
		{"issue create -p 1 --title T --labels bug --confidential=false", `POST /projects/1/issues {"confidential":false,"labels":["bug"],"title":"T"}`},
		{"issue close -p 1 3", `PUT /projects/1/issues/3 {"state_event":"close"}`},
		{"issue note -p 1 3 --message hi", `POST /projects/1/issues/3/notes {"body":"hi"}`},
		{"project create x --repository-type scion", `POST /projects {"name":"x","repository_type":"scion"}`},
		{"project create x --import-url https://h/a.git", `POST /projects {"import_url":"https://h/a.git","name":"x"}`},
		{"project import a/b", "GET /projects/a%2Fb/import"},
		{`project update 1 --logo=`, `PUT /projects/1 {"avatar":""}`},
		{"scion changes -p 1", "GET /projects/1/scion/changes?page=1&per_page=20"},
		{"scion branch -p 1 1fcb6fba535a", "POST /projects/1/scion/changes/1fcb6fba535a/branch {}"},
		{"mr merge -p 1 3 --remove-source-branch --message m", `PUT /projects/1/merge_requests/3/merge {"merge_commit_message":"m","should_remove_source_branch":true}`},
		{"commit count -p 1 feat/x", "GET /projects/1/repository/commits/feat%2Fx/sequence"},
		{"branch delete -p 1 feat/x", "DELETE /projects/1/repository/branches/feat%2Fx"},
		{"pipeline run -p 1 --ref main -V A=1 -V B=x=y", `POST /projects/1/pipeline {"ref":"main","variables":[{"key":"A","value":"1"},{"key":"B","value":"x=y"}]}`},
		{"job ls -p 1 --scope failed,success", "GET /projects/1/jobs?page=1&per_page=20&scope%5B%5D=failed&scope%5B%5D=success"},
		{"variable create -p 1 --key K --value /kv/a:b --vault", `POST /projects/1/variables {"key":"K","value":"/kv/a:b","vault":true}`},
		{"variable delete -p 1 A --environment prod", "DELETE /projects/1/variables/A?filter%5Benvironment_scope%5D=prod"},
		{"variable update -p 1 A --new-key B", `PUT /projects/1/variables/A {"new_key":"B"}`},
		{"variable group create -g a/b --key K --value v", `POST /groups/a%2Fb/variables {"key":"K","value":"v"}`},
		{"bump-rule create -p 1 --name prod --branch main --git https://h/a.git --variable V --file a.yml --tags x,image.tag", `POST /v1/projects/1/bump-rules {"branch":"main","file":"a.yml","git":"https://h/a.git","name":"prod","tags":["x","image.tag"],"variable":"V"}`},
		{"bump-rule create -p 1 --name prod --protected-tag v* --git https://h/a.git --variable V --file a.yml --tags x", `POST /v1/projects/1/bump-rules {"file":"a.yml","git":"https://h/a.git","name":"prod","protected_tag":"v*","tags":["x"],"variable":"V"}`},
		{"bump-rule update -p 1 4 --target-branch main,prod", `PUT /v1/projects/1/bump-rules/4 {"target_branches":["main","prod"]}`},
		{"bump-rule update -p a/b 4 --enabled=false", `PUT /v1/projects/a%2Fb/bump-rules/4 {"enabled":false}`},
		{"bump-rule run -p 1 4 --ref main --force", `POST /v1/projects/1/bump-rules/4/run {"force":true,"ref":"main"}`},
		{"bump-rule export -p 1 --ids 4,5", "GET /v1/projects/1/bump-rules-export?ids=4%2C5"},
		{"mirror-rule create -p 1 --branch release/* --git https://h/a.git --variable V --target-branch main,prod", `POST /v1/projects/1/mirror-rules {"branch":"release/*","git":"https://h/a.git","target_branches":["main","prod"],"variable":"V"}`},
		{"mirror-rule update -p 1 4 --protocol scion", `PUT /v1/projects/1/mirror-rules/4 {"protocol":"scion"}`},
		{"mirror-rule run -p 1 4 --force --ref release/1", `POST /v1/projects/1/mirror-rules/4/run {"force":true,"ref":"release/1"}`},
		{"label export -p 1", "GET /v1/projects/1/labels-export"},
		{"board export -p 1", "GET /v1/projects/1/boards-export"},
		{"board create -p 1 --name Dev", `POST /projects/1/boards {"name":"Dev"}`},
		{"mirror-rule export -p 1 --ids 4", "GET /v1/projects/1/mirror-rules-export?ids=4"},
		{"epic ls -g a/b --state opened --parent-id None", "GET /groups/a%2Fb/epics?page=1&parent_id=None&per_page=20&state=opened"},
		{"epic create -g a/b --title T --due-date 2030-01-31 --parent-id 4", `POST /groups/a%2Fb/epics {"due_date_fixed":"2030-01-31","parent_id":4,"title":"T"}`},
		{"epic add-issue -g a/b 2 31", "POST /groups/a%2Fb/epics/2/issues/31 {}"},
		{"epic remove-epic -g a/b 2 7", "DELETE /groups/a%2Fb/epics/2/epics/7"},
		{"epic close-all -g a/b 2", "POST /v1/groups/a%2Fb/epics/2/close {}"},
		{"skill create -p 1 --name a --description d --content c --branch b", `POST /v1/projects/1/skills {"branch":"b","content":"c","description":"d","name":"a"}`},
		{"skill update -p 1 a --new-name b", `PUT /v1/projects/1/skills/a {"name":"b"}`},
		{"skill sync -p a/b", "POST /v1/projects/a%2Fb/skills-sync {}"},
		{"skill group delete -g a/b x", "DELETE /v1/groups/a%2Fb/skills/x"},
		{"runner pause 4", `PUT /runners/4 {"paused":true}`},
		{"schedule run -p 1 2", "POST /projects/1/pipeline_schedules/2/play {}"},
		{"admin runner create --run-untagged", `POST /user/runners {"run_untagged":true,"runner_type":"instance_type"}`},
		{"admin vault set --url https://v.example.com --token t", `PUT /v1/admin/vault {"token":"t","url":"https://v.example.com"}`},
		{"admin infrastructure set cwcloud --api-key k --url https://c.example.com", `PUT /v1/admin/infrastructure/providers/cwcloud {"api_key":"k","url":"https://c.example.com"}`},
		{"package ls -p a/b --type npm --search ui", "GET /projects/a%2Fb/packages?package_name=ui&package_type=npm&page=1&per_page=20"},
		{"package group ls -g a/b", "GET /groups/a%2Fb/packages?page=1&per_page=20"},
		{"package delete-file -p 1 5 9", "DELETE /projects/1/packages/5/package_files/9"},
		{"registry ls -p 1", "GET /projects/1/registry/repositories?page=1&per_page=20&tags_count=true"},
		{"registry delete-tag -p 1 12 v1.0", "DELETE /projects/1/registry/repositories/12/tags/v1.0"},
		{"store regions --kind registry --cloud scaleway", "GET /v1/infrastructure/regions?cloud=scaleway&kind=registry"},
		{"store create -p a/b registry --region fr-par", `POST /v1/projects/a%2Fb/artifacts/registry {"region":"fr-par"}`},
		{"store existing --kind registry", "GET /v1/infrastructure/existing?kind=registry"},
		{"store import -p 1 registry --existing 42", `POST /v1/projects/1/artifacts/registry {"existing":"42"}`},
		{"store group set -g a packages --access-key k --secret-key s", `PUT /v1/groups/a/artifacts/packages {"access_key":"k","secret_key":"s"}`},
		{"store create -p 1 pages --region fr-par", `POST /v1/projects/1/artifacts/pages {"region":"fr-par"}`},
		{"pages get -p a/b", "GET /v1/projects/a%2Fb/pages"},
		{"pages ls -p 1", "GET /v1/projects/1/pages/deployments?page=1&per_page=20"},
		{"pages restore -p 1 42", "POST /v1/projects/1/pages/deployments/42/restore {}"},
		{"pages delete -p 1", "DELETE /projects/1/pages"},
		{"pages access -p 1 --level public", `PUT /projects/1 {"pages_access_level":"public"}`},
		{"pages domain add -p 1 --domain www.example.com", `POST /projects/1/pages/domains {"domain":"www.example.com"}`},
		{"pages domain verify -p 1 www.example.com", "PUT /projects/1/pages/domains/www.example.com/verify {}"},
		{"store refresh -p 1 registry", "POST /v1/projects/1/artifacts/registry/key {}"},
		{"admin infrastructure set cwcloud --reuse-mail", `PUT /v1/admin/infrastructure/providers/cwcloud {"reuse_mail":true}`},
		{"admin vault secret list /kv/team/", `GET /v1/admin/vault/tree?path=%2Fkv%2Fteam%2F`},
		{"admin vault secret set /kv/a b=c=d --remove x", `PUT /v1/admin/vault/secret {"entries":[{"key":"b","value":"c=d"}],"path":"/kv/a","remove":["x"]}`},
		{"admin vault secret delete /kv/a", `DELETE /v1/admin/vault/secret?path=%2Fkv%2Fa`},
		{"admin vault secret wrap /kv/a --keys b --ttl 1h", `POST /v1/admin/vault/wrap {"keys":["b"],"path":"/kv/a","ttl":3600}`},
		{"admin vault secret wrap b=c", `POST /v1/admin/vault/wrap {"entries":[{"key":"b","value":"c"}],"ttl":86400}`},
		{"admin vault secret unwrap tok", `POST /v1/admin/vault/unwrap {"token":"tok"}`},
		{"application create --name Wiki --redirect-uri https://wiki.example.com/cb --scopes openid,email", `POST /v1/user/applications {"name":"Wiki","redirect_uri":"https://wiki.example.com/cb","scopes":["openid","email"]}`},
		{"application group renew-secret -g a/b 4", "POST /v1/groups/a%2Fb/applications/4/renew-secret {}"},
		{"application accepted revoke 4", "DELETE /v1/user/authorized_applications/4"},
		{"admin application update 4 --trusted --confidential=false", `PUT /applications/4 {"confidential":false,"trusted":true}`},
		{"admin application saml create --name Wiki --metadata-file testdata/logo.svg", `POST /v1/admin/saml/applications {"metadata":"\u003csvg/\u003e\n","name":"Wiki"}`},
		{"admin application saml update 4 --name-id email", `PUT /v1/admin/saml/applications/4 {"name_id":"email"}`},
		{"admin user approve 4", "POST /users/4/approve {}"},
		{"admin user reset-mfa 4", "DELETE /v1/admin/users/4/mfa | PATCH /users/4/disable_two_factor"},
		{"admin token revoke 4", "DELETE /personal_access_tokens/4"},
		{"admin ip ls --banned", "GET /v1/admin/ips?banned=true&page=1&per_page=20"},
		{"admin ip ban 1.2.3.4 --reason spam", `POST /v1/admin/ips/1.2.3.4/ban {"reason":"spam"}`},
		{"admin ip unban 1.2.3.4", "DELETE /v1/admin/ips/1.2.3.4/ban"},
		{"admin integration set slack --webhook https://hooks.slack.com/x --push=false", `PUT /v1/admin/integrations/slack {"push_events":false,"webhook":"https://hooks.slack.com/x"}`},
		{"admin integration test slack", "POST /v1/admin/integrations/slack/test {}"},
		{"integration set discord --issues=false -p a/b", `PUT /projects/a%2Fb/integrations/discord {"issues_events":false}`},
		{"integration test discord -p a/b", "POST /v1/projects/a%2Fb/integrations/discord/test {}"},
		{"admin audit ls --user-id 4 --result failure", "GET /v1/admin/audit?page=1&per_page=20&result=failure&user_id=4"},
		{"admin token impersonation revoke 4 5", "DELETE /users/4/impersonation_tokens/5"},
		{"admin backup create", "POST /v1/backup {}"},
		{"admin backup create --purge-old", `POST /v1/backup {"purge_old_backups":true}`},
		{"admin backup get 4", "GET /v1/backup/4"},
		{"admin storage show", "GET /v1/storage"},
		{"admin storage move", "POST /v1/storage/move {}"},
		{"admin remote create --url https://gitlab.example.com --token t --group acme --send-mails=false", `POST /v1/admin/remotes {"group":"acme","send_mails":false,"token":"t","url":"https://gitlab.example.com"}`},
		{"admin remote import 3", "POST /v1/admin/remotes/3/import {}"},
		{"admin remote resolve 3 4 --resolution merge_request", `POST /v1/admin/remotes/3/conflicts/4 {"resolution":"merge_request"}`},
		{"admin metrics ls --search http --label method=GET --label status=500", "GET /v1/admin/metrics?labels%5B%5D=method%3DGET&labels%5B%5D=status%3D500&page=1&per_page=20&search=http"},
		{"admin appearance update --theme blue --custom-css=", `PUT /v1/appearance {"custom_css":"","theme":"blue"}`},
		{"admin appearance update --noindex=false", `PUT /v1/appearance {"noindex":false}`},
		{"admin appearance update --custom-css-file testdata/look.css --logo-file testdata/logo.svg", `PUT /v1/appearance {"custom_css":"a { color: red }\n","logo":"data:image/svg+xml;base64,PHN2Zy8+Cg=="}`},
		{"admin variable delete K", "DELETE /admin/ci/variables/K"},
		{"admin settings update --signup-enabled --signup-role external_reporter", `PUT /application/settings {"signup_enabled":true,"signup_role":"external_reporter"}`},
		{"admin user update 3 --instance-role default", `PUT /users/3 {"instance_role":"default"}`},
		{"admin user memberships 3", `GET /users/3/memberships?page=1&per_page=20`},
		{"admin settings update --require-mfa --domain-allowlist a.example.com", `PUT /application/settings {"domain_allowlist":["a.example.com"],"require_two_factor_authentication":true}`},
		{"project fork a/b --group c", `POST /projects/a%2Fb/fork {"namespace_path":"c"}`},
		{"api -f a=true -f b=x /x", `POST /x {"a":true,"b":"x"}`},
		{"api -X get -f a=1 /x?b=2", "GET /x?b=2&a=1"},
		{"api /v1/session", "GET /v1/session"},
	} {
		seen := server(t, nil)
		_, _ = run(strings.Fields(c.args)...)
		if got := strings.Join(*seen, " | "); got != c.want {
			t.Errorf("%s\n got %s\nwant %s", c.args, got, c.want)
		}
	}
}

func TestLogo(t *testing.T) {
	seen := server(t, map[string]string{"PUT /groups/a%2Fb": `{"id":1}`})
	file := filepath.Join(t.TempDir(), "logo.png")
	if err := os.WriteFile(file, []byte("a picture"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := run("group", "update", "a/b", "--name", "B", "--logo", file); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"PUT /groups/a%2Fb", `name="name"`, `name="avatar"; filename="logo.png"`, "a picture"} {
		if !strings.Contains((*seen)[0], want) {
			t.Errorf("%s isn't in %s", want, (*seen)[0])
		}
	}
}

func TestUsersAndGroupsByName(t *testing.T) {
	seen := server(t, map[string]string{"GET /users": `[{"id":7}]`, "GET /groups/a%2Fb": `{"id":9}`, "POST /projects": `{}`, "PUT /projects/1/issues/2": `{}`})
	if _, err := run("issue", "update", "2", "-p", "1", "--assignees", "@bob"); err != nil {
		t.Fatal(err)
	}
	if _, err := run("project", "create", "x", "-g", "a/b"); err != nil {
		t.Fatal(err)
	}
	want := `GET /users?username=bob | PUT /projects/1/issues/2 {"assignee_ids":[7]} | GET /groups/a%2Fb?with_projects=false | POST /projects {"name":"x","namespace_id":9}`
	if got := strings.Join(*seen, " | "); got != want {
		t.Errorf("got %s", got)
	}
}

func TestWatchAndLog(t *testing.T) {
	pollEvery = time.Millisecond
	step := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status := map[bool]string{true: "running", false: "failed"}[step < 2]
		switch r.URL.Path {
		case "/api/v4/projects/1/jobs/5", "/api/v4/projects/1/pipelines/9":
			step++
			_, _ = w.Write([]byte(`{"id":9,"status":"` + map[bool]string{true: "running", false: "failed"}[step < 3] + `"}`))
		case "/api/v4/projects/1/pipelines/9/jobs":
			_, _ = w.Write([]byte(`[{"id":5,"name":"test","stage":"s","status":"` + status + `"}]`))
		case "/api/v4/projects/1/jobs/5/trace":
			_, _ = w.Write([]byte([]string{"", "a\nsection_st", "a\nsection_start:1:x\r\x1b[0Kb\n", "a\nsection_start:1:x\r\x1b[0Kb\nc\n"}[step]))
		}
	}))
	defer srv.Close()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GITNESS_URL", srv.URL)
	out, err := run("job", "log", "-f", "-p", "1", "5")
	if out != "a\nb\nc\n" || err == nil {
		t.Errorf("log %q, %v", out, err)
	}
	step = 0
	out, err = run("pipeline", "watch", "-p", "1", "9")
	if err == nil || strings.Count(out, "running") != 1 || !strings.Contains(out, "Pipeline 9: failed") {
		t.Errorf("watch %q, %v", out, err)
	}
}

func TestProjectPath(t *testing.T) {
	for _, c := range [][3]string{
		{"https://git.example.com/a/b.git", "https://git.example.com", "a/b"},
		{"https://user:x@git.example.com/a/b/c", "https://git.example.com:8443", "a/b/c"},
		{"https://git.example.com/forge/a/b.git", "https://git.example.com/forge", "a/b"},
		{"git@git.example.com:a/b.git", "https://git.example.com", "a/b"},
		{"ssh://git@git.example.com:2222/a/b.git", "https://git.example.com/forge", "a/b"},
		{"git@github.com:a/b.git", "https://git.example.com", ""},
		{"/srv/a.git", "https://git.example.com", ""},
	} {
		if got := projectPath(c[0], c[1]); got != c[2] {
			t.Errorf("projectPath(%s, %s) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

func TestConfigure(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GITNESS_URL", "")
	t.Setenv("GITNESS_TOKEN", "")
	if _, err := run("configure", "--url", "https://a.example.com/", "--token", "s3cret"); err != nil {
		t.Fatal(err)
	}
	out, _ := run("configure", "ls")
	if !strings.Contains(out, "https://a.example.com/") || strings.Contains(out, "s3cret") {
		t.Errorf("settings: %s", out)
	}
	info, err := os.Stat(os.Getenv("HOME") + "/.gitness/config")
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("file: %v %v", info, err)
	}
	if _, err := run("configure", "set", "nope", "x"); err == nil {
		t.Error("an unknown setting is accepted")
	}
}

func rpc(t *testing.T, h http.Handler, body string) map[string]any {
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out struct {
		Result map[string]any
		Error  any
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if out.Error != nil {
		return map[string]any{"error": out.Error}
	}
	return out.Result
}

// The tools of the administration are only offered to an administrator.
func TestAdminTools(t *testing.T) {
	for user, want := range map[string]bool{`{"id":1,"is_admin":true}`: true, `{"id":1,"is_admin":false}`: false, `{"id":1}`: false} {
		server(t, map[string]string{"GET /user": user, "GET /users": `[]`})
		h := mcp.NewServer(func() *cobra.Command { return New("test") }, "test")
		list, _ := json.Marshal(rpc(t, h, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		out := rpc(t, h, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"admin_user_ls"}}`)
		if strings.Contains(string(list), `"admin_user_ls"`) != want || (out["error"] == nil) != want || !strings.Contains(string(list), `"gitness_user_ls"`) {
			t.Errorf("%s: %v", user, out)
		}
	}
}

func TestMCP(t *testing.T) {
	seen := server(t, map[string]string{"POST /projects/a%2Fb/issues": `{"iid":1,"title":"T"}`, "GET /projects/a%2Fb": `{"id":3}`})
	newRoot := func() *cobra.Command { return New("test") }
	h := mcp.NewServer(newRoot, "test")

	tools := map[string]mcp.Tool{}
	for _, tool := range mcp.Tools(newRoot()) {
		tools[tool.Name] = tool
		if len(tool.Name) > 64 {
			t.Errorf("%s: the name is too long", tool.Name)
		}
	}
	for _, name := range []string{"gitness_configure", "gitness_configure_get", "gitness_ai_mcp", "gitness_project_clone", "gitness_mr_checkout", "gitness_job_artifacts", "gitness_pipeline_watch"} {
		if _, ok := tools[name]; ok {
			t.Errorf("%s is served", name)
		}
	}
	// What a command does is read from its method.
	for name, want := range map[string][2]bool{"gitness_issue_ls": {true, false}, "gitness_issue_create": {false, false}, "gitness_mr_create": {false, false}, "gitness_group_create": {false, false},
		"gitness_pipeline_run": {false, false}, "gitness_project_delete": {false, true}, "gitness_api": {false, true}} {
		if a := tools[name].Annotations; a.ReadOnly != want[0] || a.Destructive != want[1] {
			t.Errorf("%s: %+v", name, a)
		}
	}
	for _, c := range []struct {
		args   map[string]any
		writes bool
	}{{map[string]any{"path": "/x"}, false}, {map[string]any{"path": "/x", "method": "get", "field": []any{"a=1"}}, false},
		{map[string]any{"path": "/x", "field": []any{"a=1"}}, true}, {map[string]any{"path": "/x", "method": "DELETE"}, true}, {map[string]any{"path": "/x", "method": 1.0}, true}} {
		if tools["gitness_api"].Writes(c.args) != c.writes {
			t.Errorf("api %v: writes should be %v", c.args, c.writes)
		}
	}
	if s := tools["gitness_api"].InputSchema["properties"].(map[string]any); s["input"] != nil {
		t.Error("the agent could read the files of the machine")
	}

	// A comma, a dash or an option in a value stay a value.
	out := rpc(t, h, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gitness_issue_create","arguments":{"project":"a/b","title":"--x","labels":["a,b","c \"d\""],"weight":3}}}`)
	if out["isError"] != false || (*seen)[1] != `POST /projects/a%2Fb/issues {"labels":["a,b","c \"d\""],"title":"--x","weight":3}` {
		t.Errorf("%v %v", out, *seen)
	}
	out = rpc(t, h, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gitness_project_delete","arguments":{"project":"--help"}}}`)
	if out["isError"] != true || (*seen)[2] != "DELETE /projects/--help" {
		t.Errorf("%v %v", out, *seen)
	}
	if out := rpc(t, h, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gitness_project_get","arguments":{"project":"a/b","nope":1}}}`); out["isError"] != true {
		t.Errorf("an unknown parameter is accepted: %v", out)
	}
	if out := rpc(t, h, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gitness_project_get","arguments":{"project":"a/b","output":"json"}}}`); !strings.Contains(out["content"].([]any)[0].(map[string]any)["text"].(string), `"id": 3`) {
		t.Errorf("%v", out)
	}

	for origin, want := range map[string]int{"": 202, "http://localhost:3000": 202, "https://evil.example.com": 403} {
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("origin %q: %d", origin, rec.Code)
		}
	}
}
