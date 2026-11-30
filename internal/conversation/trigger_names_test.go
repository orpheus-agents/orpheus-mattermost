package conversation

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/orpheus-agents/orpheus-mattermost/internal/config"
	"github.com/orpheus-agents/orpheus-mattermost/internal/mattermost"
)

func namedWorkflow(t *testing.T, fields string) config.Workflow {
	t.Helper()
	dir := t.TempDir()
	file := "---\nid: assistant\nrevision: '1'\nreconcile_from: '2026-01-01T00:00:00Z'\nprofile: default\nsandbox_template: assistant\nmattermost: {base_url: 'https://chat.example.com', token_env: MM_TOKEN}\n" + fields + "\n---\n"
	if err := os.WriteFile(filepath.Join(dir, "assistant.md"), []byte(file), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WORKFLOWS_DIR", dir)
	t.Setenv("AUTO_CONTINUE_FROM", "2026-12-01T12:00:00Z")
	t.Setenv("ORPHEUS_BASE_URL", "http://orpheus:8080")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Workflows[0]
}

func TestAddressesBot(t *testing.T) {
	w := namedWorkflow(t, "trigger_names: [Orpheus, Орфей, Орфеюшка, Орфи, 'Ops Bot', '@helper', 'C++']\ntrigger_name_regex: 'орфей(?:-[0-9]+)?'")
	for _, tc := range []struct {
		body string
		want bool
	}{
		{"Orpheus check", true},
		{"orpheus, check", true},
		{"Орфей", true},
		{"орфей!", true},
		{"Орфеюшка: проверь", true},
		{"орфеюшка…", true},
		{"Орфи.", true},
		{"Orpheus. Check the logs", true},
		{"Orpheus... check the logs", true},
		{"Orpheus. **Check the logs**", true},
		{"Orpheus. \nCheck the logs", true},
		{"Orpheus.  \nCheck the logs", true},
		{"Orpheus.\t\nCheck the logs", true},
		{"Orpheus.  \r\nCheck the logs", true},
		{"Orpheus.**Check the logs**", false},
		{"orpheus.simla.tech просто убираю с окты?", false},
		{"Orpheus.Example.COM/path", false},
		{"орфей-42.example.org", false},
		{"орфи?", true},
		{"ОРФЕЙ-42: проверь", true},
		{"  OPS BOT\u00a0check", true},
		{"@helper check", true},
		{"ask @current about this", true},
		{"C++ check", true},
		{"Орфей, **проверь**", true},
		{"Орфей [проверь](https://example.com)", true},
		{"Орфей\r\nпроверь", true},
		{"\nОрфей\nпроверь", true},
		{"Вчера Орфей проверил логи", false},
		{"Вчера\nОрфей проверил логи", false},
		{"Орфейский отчёт", false},
		{"Орфей-42а", false},
		{"Орфей-лог", false},
		{"Орфей_тест", false},
		{"Орфей[ский](https://example.com)", false},
		{"Орфей**ский**", false},
		{"**Орфей**, проверь", false},
		{"`Орфей`, проверь", false},
		{"    Орфей, проверь", false},
		{"~~~\nОрфей\n~~~", false},
		{"> Орфей, проверь", false},
		{"> цитата\n\nОрфей, проверь", false},
		{"[Орфей](https://example.com)", false},
		{"[link]: https://example.com\n\nОрфей, проверь", false},
		{"![Орфей](https://example.com)", false},
		{"\\@helper check", false},
		{"@orpheus check", false},
		{"C+ check", false},
		{"", false},
	} {
		t.Run(tc.body, func(t *testing.T) {
			if got := AddressesBot(tc.body, w, "current"); got != tc.want {
				t.Fatalf("AddressesBot(%q) = %t, want %t", tc.body, got, tc.want)
			}
		})
	}
}

func TestAddressRegexUsesOnlyOpeningProse(t *testing.T) {
	w := namedWorkflow(t, "trigger_name_regex: '.+'")
	for _, body := range []string{"https://example.com/request", "www.example.com", "`task`", "[task](https://example.com)", "# heading", "   "} {
		if AddressesBot(body, w, "current") {
			t.Errorf("matched non-prose %q", body)
		}
	}
	if !AddressesBot("task, `code`", w, "current") {
		t.Error("plain text before Markdown did not match")
	}
	w = namedWorkflow(t, `trigger_name_regex: '\b'`)
	if AddressesBot("no name", w, "current") {
		t.Error("accepted a zero-width match")
	}
}

func TestAddressRegexSeesTrailingWhitespace(t *testing.T) {
	w := namedWorkflow(t, "trigger_name_regex: 'Orpheus[.]$'")
	if !AddressesBot("Orpheus.\nCheck the logs", w, "current") {
		t.Fatal("end-anchored address did not match")
	}
	for _, body := range []string{
		"Orpheus. \nCheck the logs",
		"Orpheus.  \nCheck the logs",
		"Orpheus.\t\nCheck the logs",
		"Orpheus.  \r\nCheck the logs",
		"Orpheus. **Check the logs**",
	} {
		if AddressesBot(body, w, "current") {
			t.Errorf("end-anchored address matched %q", body)
		}
	}
}

func TestNamedTriggerAuthorPolicy(t *testing.T) {
	w := namedWorkflow(t, "trigger_names: [Орфей]\ntrigger_bot_ids: ["+id(3)+"]")
	b := Builder{Workflow: w, Bot: mattermost.User{ID: id(9), Username: "orpheus"}}
	for _, tc := range []struct {
		name, channel, body string
		author              int
		bot, webhook        bool
		existing, want      bool
	}{
		{name: "public root", channel: "O", author: 1, body: "Орфей, check", want: true},
		{name: "continue thread", channel: "P", author: 1, body: "Орфей, check", existing: true, want: true},
		{name: "allowed bot", channel: "G", author: 3, bot: true, body: "Орфей, check", want: true},
		{name: "foreign webhook", channel: "O", author: 4, webhook: true, body: "Орфей, check"},
		{name: "own bot", channel: "O", author: 9, bot: true, body: "Орфей, check"},
		{name: "own bot DM", channel: "D", author: 9, bot: true, body: "Орфей, check"},
		{name: "own bot mention", channel: "O", author: 9, bot: true, body: "@orpheus check", want: true},
		{name: "DM without name", channel: "D", author: 1, body: "check", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			post := mattermost.Post{UserID: id(tc.author), Message: tc.body}
			if tc.webhook {
				post.Props = map[string]json.RawMessage{"from_webhook": json.RawMessage(`true`)}
			}
			if got := b.Trigger(post, mattermost.Channel{Type: tc.channel}, tc.existing, mattermost.User{IsBot: tc.bot}); got != tc.want {
				t.Fatalf("Trigger = %t, want %t", got, tc.want)
			}
		})
	}
	b.Workflow.StartOnMention = new(false)
	post := mattermost.Post{UserID: id(1), Message: "check"}
	channel := mattermost.Channel{Type: "O"}
	if !b.Trigger(post, channel, false, mattermost.User{}) || b.Trigger(post, channel, true, mattermost.User{}) {
		t.Fatal("start_on_mention disabled the mention requirement outside the first request")
	}
}

func TestHumanTriggerRespectsLeadingMention(t *testing.T) {
	w := namedWorkflow(t, "trigger_names: [Орфей]")
	b := Builder{Workflow: w, Bot: mattermost.User{ID: id(9), Username: "orpheus"}}
	for _, tc := range []struct {
		name, message, username string
		allowFirst, want        bool
	}{
		{name: "other before explicit bot", message: " \n@titov_v, проверь. cc @orpheus"},
		{name: "other before open first request", message: "@titov-v: посмотри", allowFirst: true},
		{name: "broadcast before open first request", message: "@channel привет", allowFirst: true},
		{name: "actual bot before other", message: "@ORPHEUS, проверь @titov_v", want: true},
		{name: "bot with punctuation", message: "@orpheus. Проверь", want: true},
		{name: "non-leading bot mention with mixed punctuation", message: "Проверь, @orpheus:- пожалуйста", want: true},
		{name: "non-leading extended handle", message: "Проверь, @orpheus:-remote пожалуйста"},
		{name: "distinct dotted username", message: "@orpheus.example, cc @orpheus"},
		{name: "Unicode letters extend bot token", message: "@orpheusбот help"},
		{name: "Unicode after a dot extends bot token", message: "@orpheus.бот help"},
		{name: "Unicode numbers extend bot token", message: "@orpheus² help"},
		{name: "another at sign extends bot token", message: "@orpheus@alice help"},
		{name: "non-handle prefix doesn't veto later bot mention", message: "@aliceбот cc @orpheus", want: true},
		{name: "actual username ends in period", username: "orpheus.", message: "@orpheus. Проверь", want: true},
		{name: "Setext leading mention", message: "@alice, please review\n---\n\ncc @orpheus"},
		{name: "digit-prefixed recipient", message: "@123support, cc @orpheus"},
		{name: "named bot before other", message: "Орфей, помоги @titov_v", want: true},
		{name: "indented code is passive context", message: "    @titov_v\n\n@orpheus помоги", want: true},
		{name: "inline code is passive context", message: "`@titov_v` есть такой логин, @orpheus помоги", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := b
			if tc.username != "" {
				b.Bot.Username = tc.username
			}
			b.Workflow.StartOnMention = new(!tc.allowFirst)
			p := mattermost.Post{UserID: id(3), Message: tc.message}
			if got := b.Trigger(p, mattermost.Channel{Type: "O"}, !tc.allowFirst, mattermost.User{ID: p.UserID}); got != tc.want {
				t.Fatalf("Trigger = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestLeadingMentionUsesKnownExactRecipientBeforePunctuation(t *testing.T) {
	for _, tc := range []struct {
		name       string
		bot        string
		body       string
		recipients []string
		want       bool
	}{
		{name: "punctuation", bot: "orpheus", body: "@orpheus. help", want: true},
		{name: "trailing colon", bot: "orpheus", body: "@orpheus: help", want: true},
		{name: "remote handle does not address local bot", bot: "orpheus", body: "@orpheus:remote help", recipients: []string{"orpheus:remote"}},
		{name: "remote recipient wins over a later bot mention", bot: "orpheus", body: "@orpheus:remote, cc @orpheus", recipients: []string{"orpheus:remote"}},
		{name: "remote recipient with punctuation", bot: "orpheus", body: "@alice:remote:, cc @orpheus", recipients: []string{"alice:remote"}},
		{name: "unclaimed colon token permits a later bot mention", bot: "orpheus", body: "@alice:notes cc @orpheus", recipients: []string{"alice"}, want: true},
		{name: "punctuation after a different recipient still blocks", bot: "orpheus", body: "@alice: cc @orpheus"},
		{name: "exact dotted recipient", bot: "orpheus", body: "@orpheus. help", recipients: []string{"orpheus."}},
		{name: "dotted bot retains its dot", bot: "orpheus.", body: "@orpheus. help", want: true},
		{name: "Unicode letters extend bot token", bot: "orpheus", body: "@orpheusбот help"},
		{name: "non-handle prefix doesn't veto later bot mention", bot: "orpheus", body: "@aliceбот cc @orpheus", want: true},
		{name: "64-character handle vetoes a later bot mention", bot: "orpheus", body: "@" + strings.Repeat("a", 64) + " cc @orpheus"},
		{name: "65-character token allows a later bot mention", bot: "orpheus", body: "@" + strings.Repeat("a", 65) + " cc @orpheus", want: true},
		{name: "64-character handle with trailing punctuation still vetoes", bot: "orpheus", body: "@" + strings.Repeat("a", 64) + ". cc @orpheus"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, key, source := builder(t)
			b.Bot.Username = tc.bot
			source.mentionRecipients = tc.recipients
			p := mattermost.Post{ID: key.Root, UserID: id(3), ChannelID: key.Channel, Message: tc.body, CreateAt: 1}
			env, _, err := b.BuildMessages(t.Context(), key, mattermost.Channel{ID: key.Channel, Type: "O"}, []mattermost.Post{p}, Snapshot{}, true, time.Now())
			if err != nil || (env.Anchor == p.ID) != tc.want {
				t.Fatalf("anchor = %q, want admission %t, err = %v", env.Anchor, tc.want, err)
			}
		})
	}
}

func TestCompetingRecipientsForColonPunctuation(t *testing.T) {
	for _, tc := range []struct {
		handle string
		want   []string
	}{
		{handle: "orpheus:"},
		{handle: "orpheus.:", want: []string{"orpheus."}},
		{handle: "orpheus:remote:", want: []string{"orpheus:remote"}},
	} {
		if got := competingRecipients(tc.handle, "orpheus"); !slices.Equal(got, tc.want) {
			t.Errorf("competingRecipients(%q) = %v, want %v", tc.handle, got, tc.want)
		}
	}
}

func TestConfiguredMentionAliasAdmission(t *testing.T) {
	w := namedWorkflow(t, "trigger_names: ['@helper', '@channel']")
	w.Since = time.Unix(0, 0)
	for _, tc := range []struct {
		name, body string
		recipients []string
		potential  bool
		want       bool
	}{
		{name: "unclaimed alias", body: "@helper check", potential: true, want: true},
		{name: "unclaimed alias with punctuation", body: "@helper. check", potential: true, want: true},
		{name: "owned alias", body: "@helper check, cc @orpheus", recipients: []string{"helper"}, potential: true},
		{name: "owned alias with punctuation", body: "@helper. check", recipients: []string{"helper"}, potential: true},
		{name: "exact dotted recipient", body: "@helper. check", recipients: []string{"helper."}, potential: true},
		{name: "broadcast", body: "@channel. check"},
		{name: "unconfigured recipient", body: "@other check, cc @orpheus"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, key, source := builder(t)
			b.Workflow = w
			source.mentionRecipients = tc.recipients
			channel := mattermost.Channel{ID: key.Channel, Type: "O"}
			p := mattermost.Post{ID: key.Root, UserID: id(3), ChannelID: key.Channel, Message: tc.body, CreateAt: 1}
			if got := b.Trigger(p, channel, false, mattermost.User{ID: p.UserID}); got != tc.potential {
				t.Fatalf("potential trigger = %t, want %t", got, tc.potential)
			}
			env, _, err := b.BuildMessages(t.Context(), key, channel, []mattermost.Post{p}, Snapshot{}, true, time.Now())
			if err != nil || (env.Anchor == p.ID) != tc.want {
				t.Fatalf("anchor = %q, want admission %t, err = %v", env.Anchor, tc.want, err)
			}
		})
	}
}
