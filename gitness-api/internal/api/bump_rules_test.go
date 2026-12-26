package api

import (
	"errors"
	"slices"
	"testing"

	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
	"gitness-api/internal/httpx"
)

func TestBumpTargetBranches(t *testing.T) {
	base := httpx.Params{"name": "x", "branch": "main", "git": "https://h/a.git", "variable": "V", "file": "a.yml", "tags": []any{"t"}}
	for name, c := range map[string]struct {
		given httpx.Params
		want  []string
		wrong bool
	}{
		"none":          {httpx.Params{}, nil, false},
		"null":          {httpx.Params{"target_branches": nil}, nil, false},
		"several":       {httpx.Params{"target_branches": []any{"main", " prod ", "main", ""}}, []string{"main", "prod"}, false},
		"an old export": {httpx.Params{"target_branch": "prod"}, []string{"prod"}, false},
		"an empty one":  {httpx.Params{"target_branch": ""}, nil, false},
		"not a name":    {httpx.Params{"target_branches": []any{"main", "a b"}}, nil, true},
		"an option":     {httpx.Params{"target_branches": []any{"--upload-pack=x"}}, nil, true},
	} {
		p, r := httpx.Params{}, &bumpRule{}
		merge(p, base)
		merge(p, c.given)
		if err := r.read(p); (err != nil) != c.wrong || !c.wrong && !slices.Equal(r.TargetBranches, c.want) {
			t.Errorf("%s: %v %v", name, r.TargetBranches, err)
		}
	}
}

func TestBranchErrors(t *testing.T) {
	input := core.InputError("There is no file a.yml in the other repository")
	list := branchErrors{{"main", input}, {"prod", input}}
	if !final(list) || final(append(slices.Clone(list), branchError{"dev", errors.New("timeout")})) {
		t.Error("another try is only for what may change")
	}
	if got, want := targetProblem(list, "V", "bump"), "main: "+string(input)+"\nprod: "+string(input); got != want {
		t.Errorf("%q", got)
	}
}

func TestTargetProblem(t *testing.T) {
	for stderr, want := range map[string]string{
		"remote: \nremote: GitLab: You are not allowed to force push\n ! [remote rejected] a -> main (pre-receive hook declined)\nerror: failed to push some refs": "The repository refuses the push: GitLab: You are not allowed to force push",
		" ! [remote rejected] a -> main (denied)\nerror: failed to push some refs":                                                                                 "The repository refuses the push",
		"remote: No\nfatal: unable to access: The requested URL returned error: 403":                                                                               "The repository refuses the change with the credentials of the variable V: No",
	} {
		if got := targetProblem(&gitx.Error{Stderr: stderr}, "V", "mirror"); got != want {
			t.Errorf("%q", got)
		}
	}
}
