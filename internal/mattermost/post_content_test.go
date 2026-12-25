package mattermost

import (
	"encoding/json"
	"testing"
)

func TestPostHasContent(t *testing.T) {
	for _, tc := range []struct {
		name, message, cards string
		file, want           bool
	}{
		{name: "text", message: "message", cards: `null`, want: true},
		{name: "file", file: true, want: true},
		{name: "whitespace message", message: " \n\t"},
		{name: "text card", cards: `[{"text":"Alert"}]`, want: true},
		{name: "title", cards: `[{"title":"Alert"}]`, want: true},
		{name: "link", cards: `[{"title_link":"https://example.com/alert"}]`, want: true},
		{name: "author link", cards: `[{"author_link":"https://example.com/source"}]`, want: true},
		{name: "image", cards: `[{"image_url":"https://example.com/status.png"}]`, want: true},
		{name: "thumbnail", cards: `[{"thumb_url":"https://example.com/status.png"}]`, want: true},
		{name: "fallback", cards: `[{"fallback":"Alert"}]`, want: true},
		{name: "footer", cards: `[{"footer":"Source"}]`, want: true},
		{name: "pretext", cards: `[{"pretext":"Alert"}]`, want: true},
		{name: "field title", cards: `[{"fields":[{"title":"Status"}]}]`, want: true},
		{name: "field text", cards: `[{"fields":[{"value":"firing"}]}]`, want: true},
		{name: "field zero", cards: `[{"fields":[{"value":0}]}]`, want: true},
		{name: "field false", cards: `[{"fields":[{"value":false}]}]`, want: true},
		{name: "nested field data", cards: `[{"fields":[{"value":{"samples":[null,0]}}]}]`, want: true},
		{name: "action label", cards: `[{"actions":[{"id":"details","name":"Show details"}]}]`, want: true},
		{name: "action option label", cards: `[{"actions":[{"options":[{"text":"Production"}]}]}]`, want: true},
		{name: "one meaningful card", cards: `[null,{},42,{"title":"Alert"},{"color":"danger"}]`, want: true},
		{name: "null cards", cards: `null`},
		{name: "no cards", cards: `[]`},
		{name: "empty cards", cards: `[null,{}, {"text":"\t\n","title":" ","image_url":null}]`},
		{name: "metadata only", cards: `[{"id":0,"color":"warning","ts":1700000000,"text":"","fields":null,"author_icon":"https://example.com/icon.png"}]`},
		{name: "unknown properties", cards: `[{"unknown":{"text":"Alert","count":0,"flag":false}}]`},
		{name: "empty fields", cards: `[{"fields":[null,{}, {"title":" ","value":{"nested":[" ",null,[],{}]},"short":true}]}]`},
		{name: "action metadata", cards: `[{"actions":[{"id":"a","type":"select","style":"primary","disabled":false,"integration":{"url":"https://example.com/action"},"options":[{"text":" ","value":"hidden"}]}]}]`},
		{name: "wrong shape", cards: `{"text":"Alert"}`},
		{name: "invalid JSON", cards: `[{"text":"Alert"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			post := Post{Message: tc.message}
			if tc.file {
				post.FileIDs = []string{"file"}
			}
			if tc.cards != "" {
				post.Props = map[string]json.RawMessage{"attachments": json.RawMessage(tc.cards)}
			}
			if got := post.HasContent(); got != tc.want {
				t.Fatalf("HasContent() = %v, want %v", got, tc.want)
			}
		})
	}
}
