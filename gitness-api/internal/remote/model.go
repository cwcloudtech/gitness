package remote

import (
	"regexp"
	"strings"
	"time"
)

// What the API says, reduced to what is copied. The dates without a time are texts.

type User struct {
	ID             int64
	Username, Name string
	Email          string
	PublicEmail    string `json:"public_email"`
	State          string
	Bot            bool
	IsAdmin        bool  `json:"is_admin"`
	External       bool  `json:"external"`
	CanCreateGroup *bool `json:"can_create_group"`
}

var botRe = regexp.MustCompile(`^((project|group)_\d+_bot(_\w+)?|ghost\d*|(support|alert|migration|security|security-policy|automation|visual-review|admin|gitlab-admin|suggested-reviewers)-bot)$`)

// Person reports an account which someone uses.
func (u *User) Person() bool {
	return u != nil && u.Username != "" && !u.Bot && !botRe.MatchString(strings.ToLower(u.Username))
}

type Member struct {
	User
	AccessLevel int    `json:"access_level"`
	ExpiresAt   string `json:"expires_at"`
}

type Group struct {
	ID          int64
	Name, Path  string
	Description string
	Visibility  string
	FullPath    string `json:"full_path"`
	ParentID    *int64 `json:"parent_id"`
	// Outside is a parent of the group which was asked for: only what its children need is copied.
	Outside bool `json:"outside,omitempty"`
}

type Project struct {
	ID                int64      `json:"id"`
	Name              string     `json:"name"`
	Path              string     `json:"path"`
	Description       string     `json:"description"`
	Visibility        string     `json:"visibility"`
	FullPath          string     `json:"path_with_namespace"`
	DefaultBranch     string     `json:"default_branch"`
	Archived          bool       `json:"archived"`
	EmptyRepo         bool       `json:"empty_repo"`
	Topics            []string   `json:"topics"`
	CreatedAt         *time.Time `json:"created_at"`
	LastActivityAt    *time.Time `json:"last_activity_at"`
	IssuesLevel       string     `json:"issues_access_level"`
	MergesLevel       string     `json:"merge_requests_access_level"`
	WikiLevel         string     `json:"wiki_access_level"`
	BuildsLevel       string     `json:"builds_access_level"`
	RepositoryLevel   string     `json:"repository_access_level"`
	ReleasesLevel     string     `json:"releases_access_level"`
	SnippetsLevel     string     `json:"snippets_access_level"`
	EnvironmentsLevel string     `json:"environments_access_level"`
	WikiEnabled       *bool      `json:"wiki_enabled"`
	LFSEnabled        *bool      `json:"lfs_enabled"`
	CIConfigPath      string     `json:"ci_config_path"`
	MergeMethod       string     `json:"merge_method"`
	SquashOption      string     `json:"squash_option"`
	PipelineSucceeds  bool       `json:"only_allow_merge_if_pipeline_succeeds"`
	Resolved          bool       `json:"only_allow_merge_if_all_discussions_are_resolved"`
	RemoveBranch      *bool      `json:"remove_source_branch_after_merge"`
	Namespace         struct {
		ID       int64  `json:"id"`
		Kind     string `json:"kind"`
		FullPath string `json:"full_path"`
	} `json:"namespace"`
	Owner      *User `json:"owner"`
	ForkedFrom *struct {
		ID int64 `json:"id"`
	} `json:"forked_from_project"`
	DeletedOn string `json:"marked_for_deletion_on"`
}

type Label struct {
	Name, Color, Description string
}

type Milestone struct {
	ID, IID            int64
	ProjectID          *int64 `json:"project_id"`
	GroupID            *int64 `json:"group_id"`
	Title, Description string
	State              string
	DueDate            string     `json:"due_date"`
	StartDate          string     `json:"start_date"`
	CreatedAt          *time.Time `json:"created_at"`
	UpdatedAt          *time.Time `json:"updated_at"`
}

// Issuable is what an issue and a merge request share.
type Issuable struct {
	ID, IID            int64
	Title, Description string
	State              string
	Author             *User
	Assignees          []*User
	Labels             []string
	Milestone          *Milestone
	CreatedAt          *time.Time `json:"created_at"`
	UpdatedAt          *time.Time `json:"updated_at"`
	ClosedAt           *time.Time `json:"closed_at"`
	Locked             *bool      `json:"discussion_locked"`
	TimeStats          struct {
		Estimate int `json:"time_estimate"`
	} `json:"time_stats"`
}

type Issue struct {
	Issuable
	Closer       *User  `json:"closed_by"`
	Type         string `json:"issue_type"`
	DueDate      string `json:"due_date"`
	StartDate    string `json:"start_date"`
	Confidential bool
}

type MergeRequest struct {
	Issuable
	Closer        *User `json:"closed_by"`
	Merger        *User `json:"merged_by"`
	MergeUser     *User `json:"merge_user"`
	Reviewers     []*User
	SourceProject *int64     `json:"source_project_id"`
	SourceBranch  string     `json:"source_branch"`
	TargetBranch  string     `json:"target_branch"`
	MergedAt      *time.Time `json:"merged_at"`
	Squash, Draft bool
	SHA           string
	MergeSHA      string `json:"merge_commit_sha"`
	SquashSHA     string `json:"squash_commit_sha"`
	Refs          *struct {
		Base  string `json:"base_sha"`
		Head  string `json:"head_sha"`
		Start string `json:"start_sha"`
	} `json:"diff_refs"`
}

type Note[P any] struct {
	ID                   int64
	Type, Body           string
	Author               *User
	CreatedAt            *time.Time `json:"created_at"`
	UpdatedAt            *time.Time `json:"updated_at"`
	System, Internal     bool
	Confidential         bool
	Resolvable, Resolved bool
	ResolvedBy           *User      `json:"resolved_by"`
	ResolvedAt           *time.Time `json:"resolved_at"`
	Position             *P
}

type Discussion[P any] struct {
	ID    string
	Notes []Note[P]
}

type Board struct {
	ID          int64
	Name        string
	HideBacklog bool `json:"hide_backlog_list"`
	HideClosed  bool `json:"hide_closed_list"`
	Lists       []struct {
		Label    *Label
		Position int
		Max      int `json:"max_issue_count"`
	}
}

type Release struct {
	Tag         string `json:"tag_name"`
	Name        string
	Description string
	Author      *User
	CreatedAt   *time.Time `json:"created_at"`
	ReleasedAt  *time.Time `json:"released_at"`
	Milestones  []Milestone
	Assets      struct {
		Links []struct {
			Name, URL string
			Type      string `json:"link_type"`
			Direct    string `json:"direct_asset_url"`
		}
	}
}

type ProtectedTag struct {
	Name   string
	Create []struct {
		Level *int `json:"access_level"`
	} `json:"create_access_levels"`
}

type ProtectedBranch struct {
	Name  string
	Force bool `json:"allow_force_push"`
	Push  []struct {
		Level *int `json:"access_level"`
	} `json:"push_access_levels"`
	Merge []struct {
		Level *int `json:"access_level"`
	} `json:"merge_access_levels"`
}
