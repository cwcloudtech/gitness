// Package assistant holds the instructions of the assistant: its skills, and the prompt to use
// gitness from another chat.
package assistant

import (
	"embed"
	"strings"
	"text/template"
)

// AssistantSkill is how the assistant works and answers, APISkill the guide of the API,
// AppearanceSkill how to change the look of the instance, which is read when it's needed.
var (
	//go:embed assistant.skill.md
	AssistantSkill string
	//go:embed api.skill.md
	APISkill string
	//go:embed appearance.skill.md
	AppearanceSkill string
	// CodeSkill is what a code harness reads instead: it has its own tools.
	//go:embed code.skill.md
	CodeSkill string
	// GitSkill and ScionSkill follow it: only the one of the kind of the repository.
	//go:embed git.skill.md
	GitSkill string
	//go:embed scion.skill.md
	ScionSkill string
	// PipelineSkill is for the work on a failed pipeline, which nobody follows.
	//go:embed pipeline.skill.md
	PipelineSkill string
	// DevSkill is for the work on an issue which nobody asked for in a comment.
	//go:embed dev.skill.md
	DevSkill string

	// Skill is what the model reads first.
	Skill = strings.TrimSpace(AssistantSkill) + "\n\n" + strings.TrimSpace(APISkill)
)

//go:embed prompt/*.md.tmpl
var prompts embed.FS

var templates = template.Must(template.New("").Option("missingkey=error").ParseFS(prompts, "prompt/*.md.tmpl"))

// PromptLanguage is the language of a template: "fr-FR" is French, English by default.
func PromptLanguage(lng string) string {
	lng, _, _ = strings.Cut(strings.ReplaceAll(strings.ToLower(strings.TrimSpace(lng)), "_", "-"), "-")
	if templates.Lookup(lng+".md.tmpl") != nil {
		return lng
	}
	return "en"
}

// ExternalPrompt is the beginning of a prompt for any chat able to send HTTP requests.
func ExternalPrompt(lng, url, key string) (string, error) {
	var b strings.Builder
	err := templates.ExecuteTemplate(&b, PromptLanguage(lng)+".md.tmpl", struct{ URL, Key string }{url, key})
	return b.String(), err
}
