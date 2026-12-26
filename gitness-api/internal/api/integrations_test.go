package api

import (
	"slices"
	"testing"

	"gitness-api/internal/notify"
)

func TestRuleMessages(t *testing.T) {
	discord, slack := notify.ChatOf("discord").Type, notify.ChatOf("slack").Type
	for name, c := range map[string]struct {
		found map[string]*integration
		want  []notify.Message
	}{
		"nothing is set":        {nil, []notify.Message{{Chat: "discord"}}},
		"Discord is turned off": {map[string]*integration{discord: {MirrorEvents: true}}, []notify.Message{}},
		"unchecked":             {map[string]*integration{discord: {Active: true, BumpEvents: true}}, []notify.Message{}},
		"checked": {map[string]*integration{discord: {Active: true}, slack: {Active: true, MirrorEvents: true}},
			[]notify.Message{{Chat: "slack", ProjectID: 7}}},
	} {
		if got := ruleMessages(c.found, 7, "mirror_events"); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v instead of %v", name, got, c.want)
		}
	}
}
