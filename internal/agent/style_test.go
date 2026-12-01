package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/daveHylde/lazythunder/internal/tb"
)

// configDir points the user config dir at a temp dir holding the given
// lazythunder files (name → content) and returns the lazythunder dir.
func configDir(t *testing.T, files map[string]string) string {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	lt := filepath.Join(dir, "lazythunder")
	os.MkdirAll(lt, 0o755)
	for name, s := range files {
		if err := os.WriteFile(filepath.Join(lt, name), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return lt
}

// reviseSystem runs ReviseDraft for d and returns the system prompt sent to the LLM.
func reviseSystem(t *testing.T, d tb.Draft) string {
	t.Helper()
	srv, reqs := llm(t, func(int) string {
		return choice(`{"content":"{\"subject\":\"\",\"to\":\"\",\"cc\":\"\",\"lines\":[\"Hi\"],\"note\":\"ok\"}"}`)
	})
	a := &Agent{URL: srv.URL, HTTP: srv.Client()}
	if _, err := a.ReviseDraft(context.Background(), d, "", nil, "say hi"); err != nil {
		t.Fatal(err)
	}
	return reqs()[0]["messages"].([]any)[0].(map[string]any)["content"].(string)
}

const (
	formalWords   = "Dear Ms./Mr. <last name>,"
	friendlyWords = "Hi <first name>!"
)

func TestReviseDraftUsesTheSendingIdentitysTone(t *testing.T) {
	configDir(t, map[string]string{"identities.json": `{"Work@Example.com": {"tone": "formal", "length": "short", "color": "red"}}`})
	sys := reviseSystem(t, tb.Draft{Kind: tb.NewMail, From: "work@example.COM"})
	if !strings.Contains(sys, formalWords) || strings.Contains(sys, friendlyWords) {
		t.Fatalf("want the formal tone only:\n%s", sys)
	}
	if !strings.Contains(sys, "Language:") || !strings.Contains(sys, "[placeholder]") {
		t.Errorf("general rules missing:\n%s", sys)
	}
}

func TestReplyGuideSectionsOverrideDefaults(t *testing.T) {
	lt := configDir(t, nil)
	sys := reviseSystem(t, tb.Draft{Kind: tb.NewMail})
	b, err := os.ReadFile(filepath.Join(lt, "reply-guide.md"))
	if err != nil || !strings.Contains(string(b), "[tone formal]\nGreeting \""+formalWords) || !strings.Contains(string(b), "[general]") {
		t.Fatalf("default guide not written on first use: %v\n%s", err, b)
	}
	if strings.Contains(sys, "# How") || !strings.Contains(sys, "Language:") {
		t.Fatalf("default guide in the prompt, comments stripped:\n%s", sys)
	}

	// an old guide: its global Tone line is no longer style; [tone friendly] is overridden
	os.WriteFile(filepath.Join(lt, "reply-guide.md"), []byte("Tone: grumpy and terse.\n\n[ Tone  Friendly ]\n# my notes\nYo <first name>, sign off with Peace.\n\n[tone formal]\n"), 0o644)
	sys = reviseSystem(t, tb.Draft{Kind: tb.NewMail})
	if !strings.Contains(sys, "Yo <first name>, sign off with Peace.") || strings.Contains(sys, friendlyWords) || strings.Contains(sys, "# my notes") {
		t.Errorf("user's friendly section must replace the default:\n%s", sys)
	}
	if strings.Contains(sys, "grumpy") || !strings.Contains(sys, "[placeholder]") {
		t.Errorf("text outside sections is ignored; missing general falls back to the default:\n%s", sys)
	}

	configDir(t, map[string]string{"identities.json": `{"me@x.no": {"tone": "formal"}}`,
		"reply-guide.md": "[tone formal]\n\n# empty: keeps the default\n"})
	if sys := reviseSystem(t, tb.Draft{Kind: tb.NewMail, From: "me@x.no"}); !strings.Contains(sys, formalWords) {
		t.Errorf("an empty section keeps the default:\n%s", sys)
	}
}

func TestAskTellsEachIdentitysTone(t *testing.T) {
	configDir(t, map[string]string{"identities.json": `{"WORK@x.no": {"tone": "formal"}}`})
	srv, seen := fakeLLM(t,
		`{"content":"","tool_calls":[{"id":"1","type":"function","function":{"name":"propose_draft","arguments":"{\"kind\":\"new\",\"from\":\"work@x.no\",\"to\":\"b@y.no\",\"body\":\"Dear Mr. B,\"}"}}]}`,
		`{"content":"Drafted."}`)
	a := &Agent{URL: srv.URL, HTTP: srv.Client(), accounts: []tb.Account{{ID: "account1", Identities: []tb.Identity{
		{ID: "id1", Email: "work@x.no", Name: "Dave Work"}, {ID: "id2", Email: "home@x.no", Name: "Dave"}}}}}
	var proposed tb.Draft
	if _, err := a.Ask(context.Background(), "write to b formally", "inbox", Hooks{Propose: func(d tb.Draft, _ string) { proposed = d }, Status: func(string) {}}); err != nil {
		t.Fatal(err)
	}
	if proposed.From != "work@x.no" {
		t.Fatalf("proposed %+v", proposed)
	}
	sys := (*seen)[0][0].Content
	for _, want := range []string{"Dave Work <work@x.no> (identity id1, tone formal, ", "Dave <home@x.no> (identity id2, tone friendly, ",
		formalWords, friendlyWords, "[placeholder]", `"note" starting with tone · length (reason)`} {
		if !strings.Contains(sys, want) {
			t.Errorf("system prompt lacks %q:\n%s", want, sys)
		}
	}
	if strings.Contains(sys, `"Hi <first name>,"`) {
		t.Errorf("a tone no identity uses (casual) is not needed:\n%s", sys)
	}
}

func TestSaveStyle(t *testing.T) {
	lt := configDir(t, map[string]string{"identities.json": `{"Me@X.no": {"tone": "casual"}, "other@x.no": {"tone": "neutral", "length": "long"}}`})
	if err := SaveStyle("", "me@x.no", Style{Tone: "formal", Length: "short"}); err != nil {
		t.Fatal(err)
	}
	if got := StyleFor("ME@x.no"); got != (Style{"formal", "short"}) {
		t.Errorf("saved style read back as %+v", got)
	}
	if got := StyleFor("other@x.no"); got != (Style{"neutral", "long"}) {
		t.Errorf("other identity %+v", got)
	}
	if b, _ := os.ReadFile(filepath.Join(lt, "identities.json")); strings.Contains(string(b), "Me@X.no") {
		t.Errorf("the old entry in another case must be replaced:\n%s", b)
	}
	configDir(t, nil)
	if err := SaveStyle("", "new@x.no", Style{Tone: "neutral", Length: "medium"}); err != nil || StyleFor("new@x.no").Tone != "neutral" {
		t.Errorf("save without a file: %v", err)
	}
}

func TestSaveStyleMovesFromTheOldEmail(t *testing.T) {
	lt := configDir(t, map[string]string{"identities.json": `{"Old@x.no": {"tone": "casual"}, "other@x.no": {"tone": "neutral"}}`})
	if err := SaveStyle("old@x.no", "new@x.no", Style{Tone: "formal", Length: "short"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(lt, "identities.json"))
	if strings.Contains(string(b), "Old@x.no") || StyleFor("new@x.no") != (Style{"formal", "short"}) || StyleFor("other@x.no").Tone != "neutral" {
		t.Errorf("the style moves to the new email, the old entry dropped, others kept:\n%s", b)
	}
	if entries, _ := os.ReadDir(lt); len(entries) != 1 {
		t.Errorf("a temp file was left behind: %v", entries)
	}
}

func TestSaveStyleKeepsAnUnreadableFile(t *testing.T) {
	broken := `{"me@x.no": {"tone": "formal"`
	lt := configDir(t, map[string]string{"identities.json": broken})
	if err := SaveStyle("", "new@x.no", Style{Tone: "neutral", Length: "medium"}); err == nil {
		t.Error("saving over a file that does not parse: want an error")
	}
	if b, _ := os.ReadFile(filepath.Join(lt, "identities.json")); string(b) != broken {
		t.Errorf("the unreadable file was overwritten:\n%s", b)
	}
}

func TestReviseDraftDefaultsToFriendly(t *testing.T) {
	for name, file := range map[string]string{
		"no file":       "",
		"other entry":   `{"home@example.com": {"tone": "formal"}}`,
		"invalid tone":  `{"me@example.com": {"tone": "grumpy"}}`,
		"broken json":   `{"me@example.com": {"tone": "formal"`,
		"tone not text": `{"me@example.com": {"tone": 3}}`,
	} {
		files := map[string]string{}
		if file != "" {
			files["identities.json"] = file
		}
		configDir(t, files)
		sys := reviseSystem(t, tb.Draft{Kind: tb.NewMail, From: "me@example.com"})
		if !strings.Contains(sys, friendlyWords) || strings.Contains(sys, formalWords) {
			t.Errorf("%s: want the friendly tone:\n%s", name, sys)
		}
	}
}

// Words from each built-in length template and the length rule.
var lengthWords = []string{"1–3 sentences in one paragraph", "1–3 short paragraphs", "lists allowed", "Move it one step towards"}

func TestReviseDraftUsesTheSendingIdentitysLengthBias(t *testing.T) {
	for file, bias := range map[string]string{
		`{"me@x.no": {"tone": "formal", "length": "short"}}`: "Length bias: short",
		`{"me@x.no": {"tone": "formal"}}`:                    "Length bias: medium",
		`{"me@x.no": {"length": "huge"}}`:                    "Length bias: medium",
	} {
		configDir(t, map[string]string{"identities.json": file})
		sys := reviseSystem(t, tb.Draft{Kind: tb.Reply, From: "me@x.no"})
		for _, want := range append([]string{bias}, lengthWords...) {
			if !strings.Contains(sys, want) {
				t.Errorf("%s: system prompt lacks %q:\n%s", file, want, sys)
			}
		}
	}
}

func TestLengthTemplatesOverrideDefaults(t *testing.T) {
	configDir(t, map[string]string{"reply-guide.md": "[length short]\nGreeting, one line, signoff.\n"})
	sys := reviseSystem(t, tb.Draft{Kind: tb.NewMail})
	if !strings.Contains(sys, "Greeting, one line, signoff.") || strings.Contains(sys, lengthWords[0]) {
		t.Errorf("user's short template must replace the default:\n%s", sys)
	}
	for _, want := range lengthWords[1:] {
		if !strings.Contains(sys, want) {
			t.Errorf("missing template falls back to the default; lacks %q:\n%s", want, sys)
		}
	}
}

func TestAskTellsEachIdentitysLengthBias(t *testing.T) {
	configDir(t, map[string]string{"identities.json": `{"work@x.no": {"tone": "formal", "length": "short"}}`})
	srv, seen := fakeLLM(t, `{"content":"ok"}`)
	a := &Agent{URL: srv.URL, HTTP: srv.Client(), accounts: []tb.Account{{ID: "account1", Identities: []tb.Identity{
		{ID: "id1", Email: "work@x.no", Name: "Work"}, {ID: "id2", Email: "home@x.no", Name: "Home"}}}}}
	if _, err := a.Ask(context.Background(), "hi", "inbox", Hooks{Status: func(string) {}}); err != nil {
		t.Fatal(err)
	}
	sys := (*seen)[0][0].Content
	for _, want := range append([]string{"(identity id1, tone formal, length short)", "(identity id2, tone friendly, length medium)"}, lengthWords...) {
		if !strings.Contains(sys, want) {
			t.Errorf("system prompt lacks %q:\n%s", want, sys)
		}
	}
}
