package notify

import (
	"encoding/json"
	"fmt"
	"strings"
)

type event struct {
	Kind         string `json:"object_kind"`
	Ref          string `json:"ref"`
	Before       string `json:"before"`
	After        string `json:"after"`
	UserName     string `json:"user_name"`
	Total        int    `json:"total_commits_count"`
	User         struct{ Name string }
	Commits      []struct{ ID, Title, URL string }
	Object       object  `json:"object_attributes"`
	Issue        *object `json:"issue"`
	MergeRequest *object `json:"merge_request"`
}

type object struct {
	ID, IID          int64
	Title, URL, Note string
	Action, Status   string
	Ref              string
}

// Project makes a message of the payload of a webhook, "" for what isn't worth one.
func Project(payload map[string]any) (title, text string) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", ""
	}
	var e event
	if json.Unmarshal(raw, &e) != nil {
		return "", ""
	}
	project, _ := payload["project"].(map[string]any)
	path, _ := project["path_with_namespace"].(string)
	address, _ := project["web_url"].(string)
	who := plain(e.User.Name)
	if e.UserName != "" {
		who = plain(e.UserName)
	}
	link := func(label, url string) string { return "[" + plain(label) + "](" + url + ")" }
	switch e.Kind {
	case "push", "tag_push":
		kind, name, view := "branch", strings.TrimPrefix(e.Ref, "refs/heads/"), "/-/commits/"
		if e.Kind == "tag_push" {
			kind, name, view = "tag", strings.TrimPrefix(e.Ref, "refs/tags/"), "/-/tags/"
		}
		switch {
		case strings.Trim(e.After, "0") == "":
			return path, fmt.Sprintf(":wastebasket: %s removed the %s %s", who, kind, plain(name))
		case strings.Trim(e.Before, "0") == "":
			return path, fmt.Sprintf(":seedling: %s pushed the new %s %s", who, kind, link(name, address+view+name))
		}
		text = fmt.Sprintf(":arrow_up: %s pushed %d commit(s) to %s", who, e.Total, link(name, address+view+name))
		for _, c := range e.Commits[max(len(e.Commits)-5, 0):] {
			text += "\n" + link(c.ID[:min(8, len(c.ID))], c.URL) + " " + plain(c.Title)
		}
		return path, text
	case "issue", "work_item":
		return path, fmt.Sprintf(":ticket: %s %s the issue %s", who, done(e.Object.Action), link(fmt.Sprintf("#%d %s", e.Object.IID, e.Object.Title), e.Object.URL))
	case "merge_request":
		return path, fmt.Sprintf(":twisted_rightwards_arrows: %s %s the merge request %s", who, done(e.Object.Action), link(fmt.Sprintf("!%d %s", e.Object.IID, e.Object.Title), e.Object.URL))
	case "note":
		on := "a commit"
		if e.Issue != nil {
			on = fmt.Sprintf("the issue #%d %s", e.Issue.IID, e.Issue.Title)
		} else if e.MergeRequest != nil {
			on = fmt.Sprintf("the merge request !%d %s", e.MergeRequest.IID, e.MergeRequest.Title)
		}
		note := []rune(e.Object.Note)
		if len(note) > 300 {
			note = append(note[:299], '…')
		}
		return path, fmt.Sprintf(":speech_balloon: %s commented %s\n%s", who, link(on, e.Object.URL), string(note))
	case "pipeline":
		emoji := map[string]string{"success": ":white_check_mark:", "failed": ":x:"}[e.Object.Status]
		if emoji == "" {
			return "", "" // the end of the pipelines only
		}
		return path, fmt.Sprintf("%s Pipeline %s on %s: %s", emoji, link(fmt.Sprintf("#%d", e.Object.ID), fmt.Sprintf("%s/-/pipelines/%d", address, e.Object.ID)), plain(e.Object.Ref), e.Object.Status)
	}
	return "", ""
}

func done(action string) string {
	switch action {
	case "open":
		return "opened"
	case "close":
		return "closed"
	case "reopen":
		return "reopened"
	case "merge":
		return "merged"
	case "approved", "approval":
		return "approved"
	case "unapproved", "unapproval":
		return "removed the approval of"
	}
	return "updated"
}

// plain keeps a name from making a link or a mention.
func plain(s string) string {
	return strings.NewReplacer("[", "(", "]", ")", "\n", " ", "@", "@\u200b", "<", "‹", ">", "›").Replace(s)
}
