package notify

import (
	"net/url"
	"regexp"
	"strings"
)

// Chat is a place which takes messages at the address of a webhook, as in GitLab.
type Chat struct {
	Slug, Title string
	// Type is the one of GitLab's integrations table.
	Type string
	body func(m Message) any
}

type m = map[string]any

// Chats are the ones of GitLab which only need the address of a webhook.
var Chats = []Chat{
	{"discord", "Discord", "Integrations::Discord", func(x Message) any {
		return m{"attachments": []m{{"color": blue, "title": x.Title, "text": x.Text}}}
	}},
	{"slack", "Slack", "Integrations::Slack", func(x Message) any {
		return m{"attachments": []m{{"color": blue, "title": slackText(x.Title), "text": slackText(x.Text), "fallback": slackText(x.Text), "mrkdwn_in": []string{"text"}}}}
	}},
	{"mattermost", "Mattermost", "Integrations::Mattermost", func(x Message) any {
		return m{"attachments": []m{{"color": blue, "title": quiet(x.Title), "text": quiet(x.Text), "fallback": quiet(x.Text)}}}
	}},
	{"microsoft-teams", "Microsoft Teams", "Integrations::MicrosoftTeams", func(x Message) any {
		body := []m{{"type": "TextBlock", "text": emojis(x.Text, "\n\n"), "wrap": true}}
		if x.Title != "" {
			body = append([]m{{"type": "TextBlock", "text": emojis(x.Title, " "), "weight": "bolder", "size": "medium", "wrap": true}}, body...)
		}
		return m{"type": "message", "attachments": []m{{"contentType": "application/vnd.microsoft.card.adaptive",
			"content": m{"type": "AdaptiveCard", "version": "1.0", "msteams": m{"width": "Full"}, "body": body}}}}
	}},
	{"hangouts-chat", "Google Chat", "Integrations::HangoutsChat", func(x Message) any { return m{"text": emojis(titled(x), "\n")} }},
	{"webex-teams", "Webex", "Integrations::WebexTeams", func(x Message) any {
		text := x.Text
		if x.Title != "" {
			text = "**" + x.Title + "**\n" + text
		}
		return m{"markdown": emojis(quiet(text), "  \n")}
	}},
	{"pumble", "Pumble", "Integrations::Pumble", func(x Message) any { return m{"text": titled(x)} }},
}

// ChatOf finds a chat by its slug, nil when it's unknown.
func ChatOf(slug string) *Chat {
	for i := range Chats {
		if Chats[i].Slug == slug {
			return &Chats[i]
		}
	}
	return nil
}

// Valid reports an address which the chat can have.
func (c *Chat) Valid(address string) bool {
	if c.Slug == "discord" {
		return Webhook(address)
	}
	u, err := url.Parse(address)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil
}

func (c *Chat) address(webhook string) string {
	if c.Slug == "discord" { // it takes the messages of Slack there
		return strings.TrimSuffix(strings.TrimRight(webhook, "/"), "/slack") + "/slack"
	}
	return webhook
}

var (
	links    = regexp.MustCompile(`\[([^\]\n]+)\]\(([^)\s]+)\)`)
	mentions = regexp.MustCompile(`@(\w)`)
	short    = regexp.MustCompile(`:[a-z_]+:`)
	pictures = map[string]string{":arrow_up:": "⬆️", ":bust_in_silhouette:": "👤", ":busts_in_silhouette:": "👥", ":envelope:": "✉️", ":fire:": "🔥", ":gear:": "⚙️",
		":hourglass:": "⏳", ":key:": "🔑", ":lock:": "🔒", ":no_entry:": "⛔", ":package:": "📦", ":robot:": "🤖", ":rocket:": "🚀", ":rotating_light:": "🚨", ":seedling:": "🌱",
		":speech_balloon:": "💬", ":ticket:": "🎫", ":twisted_rightwards_arrows:": "🔀", ":unlock:": "🔓", ":wastebasket:": "🗑️", ":white_check_mark:": "✅", ":x:": "❌"}
)

// slackText writes the links as Slack does. What it escapes can't make a mention.
func slackText(s string) string {
	s = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
	return links.ReplaceAllString(s, "<$2|$1>")
}

func titled(x Message) string {
	if x.Title == "" {
		return slackText(x.Text)
	}
	return "*" + slackText(x.Title) + "*\n" + slackText(x.Text)
}

// quiet keeps a comment from calling everyone.
func quiet(s string) string { return mentions.ReplaceAllString(s, "@\u200b$1") }

// emojis writes them for the chats which don't know their names.
func emojis(s, newline string) string {
	s = short.ReplaceAllStringFunc(s, func(name string) string {
		if p := pictures[name]; p != "" {
			return p
		}
		return name
	})
	return strings.ReplaceAll(s, "\n", newline)
}
