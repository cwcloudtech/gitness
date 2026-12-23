package mail

import (
	"bytes"
	"embed"
	"encoding/json"
	"html/template"
	"io/fs"
	"path"
	"strings"
)

//go:embed i18n/*.json
var files embed.FS

// The dictionaries, by language: the English text is the key, as in the interface.
var dictionaries = func() map[string]map[string]string {
	out := map[string]map[string]string{}
	names, _ := fs.Glob(files, "i18n/*.json")
	for _, name := range names {
		raw, err := files.ReadFile(name)
		d := map[string]string{}
		if err == nil {
			err = json.Unmarshal(raw, &d)
		}
		if err != nil {
			panic(name + ": " + err.Error())
		}
		out[strings.TrimSuffix(path.Base(name), ".json")] = d
	}
	return out
}()

// Language is the language of the e-mails for a preference of GitLab, like pt_BR or zh_CN.
func Language(preferred string) string {
	short, _, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(preferred, "-", "_")), "_")
	if dictionaries[short] == nil {
		return "en"
	}
	return short
}

// T translates a text, and puts the values in its {holes}: T("fr", "Hi {name}", "name", "Ann").
func T(lang, text string, values ...string) string {
	if x := dictionaries[lang][text]; x != "" {
		text = x
	}
	pairs := make([]string, len(values))
	for i, v := range values {
		if i%2 == 0 {
			v = "{" + v + "}"
		}
		pairs[i] = v
	}
	return strings.NewReplacer(pairs...).Replace(text)
}

// Page is what an e-mail says. Its texts are already translated.
type Page struct {
	Lang, Title string
	Lines       []string
	// Quote is what someone wrote.
	Quote string
	Facts [][2]string
	// Button and Link go together.
	Button, Link string
	Notes        []string
	// Settings and SettingsLink are the way to receive fewer e-mails.
	Settings, SettingsLink string
	Logo                   string
}

const maxQuote = 10000

var layout = template.Must(template.New("mail").Parse(`<!DOCTYPE html>
<html lang="{{.Lang}}" dir="{{if eq .Lang "ar"}}rtl{{else}}ltr{{end}}">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>{{.Title}}</title></head>
<body style="margin:0;padding:24px 12px;background:#f4f3f7;color:#28272d;font:15px/1.5 -apple-system,'Segoe UI',Roboto,Arial,sans-serif">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0"><tr><td align="center">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="max-width:620px;background:#ffffff;border:1px solid #dcdcde;border-top:4px solid #fc6d26;border-radius:6px"><tr><td style="padding:24px">
{{if .Logo}}<img src="{{.Logo}}" alt="gitness" width="120" height="64" style="display:block;border:0;margin:0 0 16px">{{end}}
<h1 style="font-size:19px;line-height:1.35;margin:0 0 12px">{{.Title}}</h1>
{{range .Lines}}<p style="margin:0 0 12px">{{.}}</p>
{{end}}{{if .Quote}}<div dir="auto" style="margin:0 0 16px;padding:12px;background:#fbfafd;border:1px solid #ececef;border-radius:4px;white-space:pre-wrap;word-break:break-word">{{.Quote}}</div>
{{end}}{{if .Facts}}<table role="presentation" cellpadding="0" cellspacing="0" style="margin:0 0 16px">{{range .Facts}}<tr><td style="padding:2px 16px 2px 0;color:#626168">{{index . 0}}</td><td dir="auto" style="padding:2px 0">{{index . 1}}</td></tr>{{end}}</table>
{{end}}{{if .Link}}<p style="margin:20px 0"><a href="{{.Link}}" style="display:inline-block;padding:9px 18px;background:#fc6d26;color:#1f1e24;font-weight:600;border-radius:4px;text-decoration:none">{{.Button}}</a></p>
{{end}}{{range .Notes}}<p style="margin:0 0 8px;color:#626168;font-size:13px">{{.}}</p>
{{end}}</td></tr></table>
{{if .Settings}}<p style="margin:12px 0 0;font-size:13px"><a href="{{.SettingsLink}}" style="color:#626168">{{.Settings}}</a></p>{{end}}
</td></tr></table></body></html>
`))

// Render writes the page in HTML, and in text.
func Render(p Page) (html, text string, err error) {
	if r := []rune(p.Quote); len(r) > maxQuote {
		p.Quote = string(r[:maxQuote]) + "…"
	}
	var b bytes.Buffer
	if err := layout.Execute(&b, p); err != nil {
		return "", "", err
	}
	parts := append([]string{p.Title}, p.Lines...)
	if p.Quote != "" {
		parts = append(parts, "> "+strings.ReplaceAll(strings.ReplaceAll(p.Quote, "\r\n", "\n"), "\n", "\n> "))
	}
	facts := make([]string, len(p.Facts))
	for i, f := range p.Facts {
		facts[i] = f[0] + ": " + f[1]
	}
	if len(facts) > 0 {
		parts = append(parts, strings.Join(facts, "\n"))
	}
	if p.Link != "" {
		parts = append(parts, p.Button+": "+p.Link)
	}
	parts = append(parts, append([]string{"--"}, p.Notes...)...)
	if p.Settings != "" {
		parts = append(parts, p.Settings+": "+p.SettingsLink)
	}
	return b.String(), strings.Join(parts, "\n\n") + "\n", nil
}

// Known reports a text which has its translations.
func Known(text string) bool { return dictionaries["fr"][text] != "" }
