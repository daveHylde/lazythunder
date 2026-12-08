package ui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/daveHylde/lazythunder/internal/agent"
	"github.com/daveHylde/lazythunder/internal/tb"
)

// composer is an agent whose model returns revs in order; prompts records
// the user prompt of each request.
func composer(t *testing.T, revs ...agent.Revision) (*agent.Agent, func() []string) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // the default reply guide
	var mu sync.Mutex
	var prompts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []agent.Msg }
		json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		prompts = append(prompts, req.Messages[1].Content)
		rev := revs[min(len(prompts), len(revs))-1]
		mu.Unlock()
		rev.Lines = strings.Split(rev.Body, "\n") // the model answers in lines
		content, _ := json.Marshal(rev)
		out, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": string(content)}}}})
		w.Write(out)
	}))
	t.Cleanup(srv.Close)
	return &agent.Agent{URL: srv.URL, HTTP: srv.Client()}, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), prompts...)
	}
}

// typeText types s into the focused input in one go, like a paste.
func typeText(m Model, s string) Model {
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)})
	return m
}

// instruct types an instruction, presses enter and delivers the agent's answer.
func instruct(t *testing.T, m Model, s string) Model {
	t.Helper()
	m, cmd := pressCmd(t, typeText(m, s), "enter")
	if !m.revising || m.compose.Value() != "" || m.draftChat[len(m.draftChat)-1] != "you: "+s {
		t.Fatalf("after enter: revising %v input %q chat %q", m.revising, m.compose.Value(), m.draftChat)
	}
	m, _ = update(m, run(t, cmd))
	return m
}

func TestReplyFromTheIdentityItWasAddressedTo(t *testing.T) {
	accts := testAccounts()
	accts[0].Identities = append(accts[0].Identities, tb.Identity{Email: "alias@work.no"}, tb.Identity{Email: "post@work.no"})
	inbox := testInbox()
	inbox[0].Recipients = []string{"Bob <bob@x.no>", "Me <ALIAS@Work.no>"}
	inbox[2].CcList = []string{"post@work.no"}
	m := testModel(t, nil)
	m, _ = update(m, foldersMsg{folders: testFolders(3, 2), accounts: accts})
	m, _ = update(m, listMsg{seq: m.listSeq, msgs: inbox})
	m.ag, _ = composer(t)
	for _, c := range []struct {
		id        int
		key, want string
	}{{1, "r", "alias@work.no"}, {3, "R", "post@work.no"}, {4, "f", "me@work.no"}} {
		for i, x := range m.msgs {
			if x.ID == c.id {
				m.mcur = i
			}
		}
		d := press(t, m, c.key).draft
		if d == nil || d.From != c.want {
			t.Errorf("%s on message %d: from %+v, want %s (the identity it was addressed to, else the account's first)", c.key, c.id, d, c.want)
		}
	}
}

func TestComposeReplyWritesAndRevises(t *testing.T) {
	m := loaded(t, nil)
	var prompts func() []string
	m.ag, prompts = composer(t,
		agent.Revision{Body: "Hi Alice,\n\nFriday works.", Note: "draft written"},
		agent.Revision{Body: "Hei Alice,\n\nFredag passer.", Note: "translated"})
	full := tb.FullMessage{Message: testInbox()[0]}
	full.Parts.Text = "Does Friday work for you?"
	m.full = &full

	m, cmd := pressCmd(t, m, "r")
	if _, ok := run(t, cmd).(replyHeadersMsg); !ok || m.mode != mDraft || !m.compose.Focused() || m.draft.Kind != tb.Reply || m.version() != 0 {
		t.Fatalf("r: mode %d focused %v draft %+v (only the recipients to read)", m.mode, m.compose.Focused(), m.draft)
	}
	if m.draft.From != "me@work.no" {
		t.Errorf("reply from %q: want the identity of the message's account, whose tone the agent writes in", m.draft.From)
	}
	if v := screen(m); !strings.Contains(v, "nothing written yet") || !strings.Contains(v, "esc close") {
		t.Fatalf("empty compose screen:\n%s", v)
	}

	m = instruct(t, m, "yes friday works")
	if m.draft.Body != "Hi Alice,\n\nFriday works." || m.version() != 1 || m.draftChat[1] != "✦ draft written (v1)" {
		t.Fatalf("v1: draft %q chat %q", m.draft.Body, m.draftChat)
	}
	if p := prompts()[0]; !strings.Contains(p, "Does Friday work for you?") || !strings.Contains(p, "nothing written yet") {
		t.Fatalf("v1 prompt lacks the original or the empty draft:\n%s", p)
	}

	m = instruct(t, m, "in Norwegian")
	if m.draft.Body != "Hei Alice,\n\nFredag passer." || m.version() != 2 || m.draftChat[3] != "✦ translated (v2)" {
		t.Fatalf("v2: draft %q chat %q", m.draft.Body, m.draftChat)
	}
	p := prompts()[1]
	for _, want := range []string{"- yes friday works\n", "Friday works.", "Instruction: in Norwegian"} {
		if !strings.Contains(p, want) {
			t.Errorf("v2 prompt lacks %q:\n%s", want, p)
		}
	}
	v := screen(m)
	if !strings.Contains(v, "Fredag passer.") || !strings.Contains(v, "translated (v2)") || !strings.Contains(v, "[2] Reply · v2") {
		t.Fatalf("screen:\n%s", v)
	}
	if strings.Count(v, "Fredag passer.") != 1 {
		t.Fatal("the draft text must not be repeated in the chat")
	}

	m = press(t, m, "u") // typing, not undo
	if m.compose.Value() != "u" || m.version() != 2 {
		t.Fatalf("u while typing: input %q version %d", m.compose.Value(), m.version())
	}
	m = press(t, m, "ctrl+z")
	if m.draft.Body != "Hi Alice,\n\nFriday works." || m.version() != 1 || len(m.draftAsks) != 1 || m.draftChat[4] != "✦ back to v1" {
		t.Fatalf("undo: draft %q asks %q chat %q", m.draft.Body, m.draftAsks, m.draftChat)
	}
}

// styleBox is the text in the box right above the agent input (the
// rightmost box on its rows), "" when there is none.
func styleBox(t *testing.T, m Model) string {
	t.Helper()
	lines := strings.Split(screen(m), "\n")
	for i, l := range lines {
		if strings.Contains(l, "│> ") {
			if i < 3 || !strings.Contains(lines[i-1], "╰") || !strings.Contains(lines[i-3], "╭") {
				return ""
			}
			top := lines[i-3]
			a := strings.LastIndex(top, "╭")
			b := a + strings.Index(top[a:], "╮")
			mid := []rune(lines[i-2])
			return strings.TrimSpace(string(mid[utf8.RuneCountInString(top[:a])+1 : utf8.RuneCountInString(top[:b])]))
		}
	}
	t.Fatalf("no input on screen:\n%s", screen(m))
	return ""
}

func TestComposeStyleNoteAboveInput(t *testing.T) {
	m := loaded(t, nil)
	m.ag, _ = composer(t,
		agent.Revision{Body: "Hi Alice,\n\nFriday works for me, see you then.", Note: "friendly · medium (sender long, bias short)"},
		agent.Revision{Body: "Hi Alice,\n\nFriday works.", Note: "friendly · short (asked shorter)"})
	m = press(t, m, "r")
	if box := styleBox(t, m); box != "" {
		t.Fatalf("no note before the first draft, box %q", box)
	}
	m = instruct(t, m, "yes friday works")
	if box := styleBox(t, m); box != "friendly · medium (sender long, bias short)" {
		t.Fatalf("v1 box %q:\n%s", box, screen(m))
	}
	m = instruct(t, m, "shorter")
	if box := styleBox(t, m); box != "friendly · short (asked shorter)" {
		t.Fatalf("v2 box %q: the latest note replaces the previous one", box)
	}
}

func TestComposeNewMailTakesRecipients(t *testing.T) {
	m := loaded(t, nil)
	m.ag, _ = composer(t, agent.Revision{To: "bob@x.no", Subject: "Friday", Body: "Hi Bob", Note: "draft written"})
	m = press(t, m, "c")
	m = instruct(t, m, "tell bob@x.no friday works")
	if m.draft.To != "bob@x.no" || m.draft.Subject != "Friday" || !strings.Contains(screen(m), "To: bob@x.no") {
		t.Fatalf("draft %+v", m.draft)
	}
}

func TestComposeEscAsksSaveOrDiscard(t *testing.T) {
	client, h := newTestHub(t)
	m := loaded(t, client)
	m.ag, _ = composer(t)
	m = press(t, m, "c", "esc") // nothing written: closes without asking
	if m.draft != nil || m.mode != mNormal || m.status != "draft discarded" {
		t.Fatalf("empty draft: %+v mode %d", m.draft, m.mode)
	}
	m = openTestDraft(m, tb.Draft{Kind: tb.Reply, ReplyTo: 1, Body: "hi\n"})
	m = press(t, m, "esc")
	if m.mode != mConfirm || !strings.Contains(statusLine(m), "Save to Drafts? y save · n discard · esc keep writing") {
		t.Fatalf("esc: mode %d line %q", m.mode, statusLine(m))
	}
	if m = press(t, m, "esc"); m.mode != mDraft || m.draft == nil {
		t.Fatal("esc on the question should keep writing")
	}
	m = press(t, m, "esc")
	m, cmd := pressCmd(t, m, "y")
	m, cmd = update(m, run(t, cmd)) // saveDraftMsg → save
	if !m.submitting || m.status != "saving draft…" {
		t.Fatalf("y: submitting %v status %q", m.submitting, m.status)
	}
	m, _ = update(m, run(t, cmd))
	wantCalls(t, h, `submit {"body":"hi\n","kind":"reply","replyTo":1,"send":false}`)
	if m.draft != nil || m.status != "saved to Drafts" {
		t.Fatalf("draft %+v status %q", m.draft, m.status)
	}
}

func TestComposeSendAsksFirst(t *testing.T) {
	client, h := newTestHub(t)
	m := loaded(t, client)
	m.ag, _ = composer(t)
	m = openTestDraft(m, tb.Draft{Kind: tb.NewMail, To: "bob@x.no", Subject: "Hi", Body: "hello\n"})
	m = press(t, m, "ctrl+s")
	if m.mode != mConfirm || m.confirm.text != "Send this message now?" || len(h.Calls()) != 0 {
		t.Fatalf("ctrl+s: mode %d", m.mode)
	}
	if m2 := press(t, m, "n"); m2.mode != mDraft || m2.draft == nil {
		t.Fatal("n should return to compose mode")
	}
	m, cmd := pressCmd(t, m, "y")
	for _, step := range subCmds(t, run(t, cmd)) {
		m, _ = update(m, run(t, step))
	}
	wantCalls(t, h, `submit {"body":"hello\n","kind":"new","send":true,"subject":"Hi","to":"bob@x.no"}`)
	if m.status != "sent" || m.draft != nil {
		t.Fatalf("status %q", m.status)
	}
}

func TestLateRevisionIgnoredForAnotherDraft(t *testing.T) {
	m := loaded(t, nil)
	m, _ = m.openDraft(tb.Draft{Kind: tb.NewMail, Body: "first"}, "")
	gen := m.draftGen
	m, _ = m.closeDraft()
	m, _ = m.openDraft(tb.Draft{Kind: tb.NewMail, Body: "second"}, "")
	m, _ = update(m, revisedMsg{gen: gen, r: agent.Revision{Body: "rewritten first"}})
	if m.draft.Body != "second" || m.version() != 1 {
		t.Fatalf("a revision of the closed draft replaced the open one: %q", m.draft.Body)
	}
	m, _ = update(m, discardMsg{gen}) // nor may a late answer to its save question
	if m.draft == nil {
		t.Fatal("late discard closed the open draft")
	}
}

func TestComposeWithAIOff(t *testing.T) {
	m := loaded(t, nil)
	m.ag = &agent.Agent{URL: "off"}
	m, cmd := pressCmd(t, m, "c")
	if cmd == nil || m.mode != mDraft || m.compose.Focused() {
		t.Fatalf("c without AI should open the editor: cmd %v mode %d", cmd != nil, m.mode)
	}
	m = editDraft(t, m, "To: bob@x.no\nSubject: Hi\n--- write below this line ---\nhello\n")
	m = press(t, m, "x", "enter")
	if m.compose.Value() != "" || m.revising || m.draft.Body != "hello\n" {
		t.Fatalf("input should be off: %q", m.compose.Value())
	}
	if v := screen(m); !strings.Contains(v, "AI is off") || !strings.Contains(v, "u undo · e editor") {
		t.Fatalf("screen:\n%s", v)
	}
	if _, cmd := pressCmd(t, m, "e"); cmd == nil {
		t.Fatal("e should open the editor")
	}
	m = press(t, m, "u")
	if m.draft.Body != "" || m.version() != 0 {
		t.Fatalf("u should undo the edit: %q", m.draft.Body)
	}
}

func TestAssistantDraftOpensAsV1(t *testing.T) {
	m := openTestDraft(loaded(t, nil), tb.Draft{Kind: tb.Reply, ReplyTo: 1, Body: "Takk!\n"})
	if m.mode != mDraft || m.version() != 1 || !strings.Contains(screen(m), "drafted by the assistant (v1)") {
		t.Fatalf("mode %d chat %q", m.mode, m.draftChat)
	}
}

func TestComposeLayouts(t *testing.T) {
	m := openTestDraft(loaded(t, nil), tb.Draft{Kind: tb.Reply, ReplyTo: 1, Body: "Takk!\n"})
	row := func(m Model, s string) int {
		for i, l := range strings.Split(screen(m), "\n") {
			if strings.Contains(l, s) {
				return i
			}
		}
		t.Fatalf("%q not on screen:\n%s", s, screen(m))
		return -1
	}
	if row(m, "[2] Reply · v1") != row(m, "✦ assistant") {
		t.Fatal("wide terminal: draft and agent side by side")
	}
	m, _ = update(m, tea.WindowSizeMsg{Width: 60, Height: 30})
	lines := strings.Split(screen(m), "\n")
	if len(lines) != 30 || row(m, "[2] Reply · v1") >= row(m, "✦ assistant") || !strings.Contains(screen(m), "Takk!") {
		t.Fatalf("narrow terminal: agent below the draft, %d rows:\n%s", len(lines), screen(m))
	}
	for _, l := range lines {
		if w := len([]rune(l)); w > 60 {
			t.Fatalf("line wider than the terminal (%d): %q", w, l)
		}
	}
}

func TestComposeInputWrapsAndTakesNewlines(t *testing.T) {
	m := loaded(t, nil)
	m.ag, _ = composer(t, agent.Revision{Body: "ok", Note: "done"})
	m = press(t, m, "r")
	long := strings.Repeat("word ", 30) + "END"
	m = typeText(m, long)
	m, _ = update(m, tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	m = typeText(m, "second line")
	if want := long + "\nsecond line"; m.compose.Value() != want {
		t.Fatalf("input %q, want %q", m.compose.Value(), want)
	}
	v := screen(m)
	for _, want := range []string{"> word", "END", "second line"} {
		if !strings.Contains(v, want) {
			t.Errorf("screen lacks %q:\n%s", want, v)
		}
	}
	if in := m.compose.View(); strings.Contains(in, "…") {
		t.Errorf("input is ellipsed:\n%s", in)
	}
	m.h = 12 // the input may take 3 rows: it scrolls
	m.layout()
	m = typeText(m, strings.Repeat(" more", 40))
	if top := ansi.Strip(m.compose.View()); strings.HasPrefix(top, "> ") || m.compose.Height() != 3 {
		t.Fatalf("long input should scroll in 3 rows, got %d:\n%s", m.compose.Height(), top)
	}
	for range 300 { // back to two rows of the first line
		m, _ = update(m, tea.KeyMsg{Type: tea.KeyBackspace})
	}
	if top := ansi.Strip(m.compose.View()); !strings.HasPrefix(top, "> word") {
		t.Fatalf("shortened input should show from its first row:\n%s", top)
	}
	want := "you: " + strings.TrimSpace(m.compose.Value())
	m = press(t, m, "enter") // enter sends
	if got := m.draftChat[0]; !m.revising || got != want {
		t.Fatalf("revising %v, sent %q", m.revising, got)
	}
}

// rowOf is the first screen row containing s, -1 when it is not on screen.
func rowOf(m Model, s string) int {
	for i, l := range strings.Split(screen(m), "\n") {
		if strings.Contains(l, s) {
			return i
		}
	}
	return -1
}

func TestComposeReplyShowsOriginalAbove(t *testing.T) {
	m := loaded(t, nil)
	m.ag, _ = composer(t)
	full := tb.FullMessage{Message: testInbox()[0]}
	var body []string
	for i := 1; i <= 60; i++ {
		body = append(body, fmt.Sprintf("orig-%02d|", i))
	}
	full.Parts.Text = strings.Join(body, "\n")
	m.full = &full
	m, cmd := pressCmd(t, m, "r")
	if _, ok := run(t, cmd).(replyHeadersMsg); !ok {
		t.Fatal("the open message is the original: only the recipients to read")
	}
	v := screen(m)
	for _, want := range []string{"From: Alice <alice@x.no>", "Date: ", "Subject: Hello", "orig-01|"} {
		if !strings.Contains(v, want) {
			t.Errorf("original pane lacks %q:\n%s", want, v)
		}
	}
	orig, draft := rowOf(m, "Original"), rowOf(m, "[2] Reply")
	if orig != 2 || draft != orig+19 { // 40 rows: 38 for the column, split 19/19
		t.Fatalf("original title row %d, draft title row %d: want 2 and 21:\n%s", orig, draft, v)
	}
	if rowOf(m, "✦ assistant") != orig {
		t.Fatalf("the agent column keeps the full height beside both:\n%s", v)
	}

	m = press(t, m, "alt+down")
	if v := screen(m); strings.Contains(v, "orig-01|") || !strings.Contains(v, "orig-20|") || !strings.Contains(v, "nothing written yet") {
		t.Fatalf("alt+down scrolls the original, not the draft:\n%s", v)
	}
	m = press(t, m, "alt+up")
	if rowOf(m, "orig-01|") < 0 {
		t.Fatalf("alt+up scrolls the original back:\n%s", screen(m))
	}
	if m.compose.Value() != "" {
		t.Fatalf("scroll keys typed into the input: %q", m.compose.Value())
	}

	m, _ = update(m, tea.WindowSizeMsg{Width: 60, Height: 30})
	lines := strings.Split(screen(m), "\n")
	if len(lines) != 30 || !(rowOf(m, "Original") < rowOf(m, "[2] Reply") && rowOf(m, "[2] Reply") < rowOf(m, "✦ assistant")) {
		t.Fatalf("narrow: original, draft, then agent, %d rows:\n%s", len(lines), screen(m))
	}
	for _, l := range lines {
		if w := ansi.StringWidth(l); w > 60 {
			t.Fatalf("line wider than the terminal (%d): %q", w, l)
		}
	}
	if rowOf(m, "orig-0") < 0 {
		t.Fatalf("original re-rendered for the new size:\n%s", screen(m))
	}
}

func TestComposeNewMailUsesFullHeight(t *testing.T) {
	m := loaded(t, nil)
	m.ag, _ = composer(t)
	m, cmd := pressCmd(t, m, "c")
	if cmd != nil || rowOf(m, "Original") >= 0 || rowOf(m, "[2] New message") != 2 {
		t.Fatalf("new mail: editor from the top, no original:\n%s", screen(m))
	}
}

func TestComposeReplyLoadsOriginal(t *testing.T) {
	client, h := newTestHub(t)
	h.set("read", map[string]any{"id": 1, "subject": "Hello", "author": "Alice <alice@x.no>",
		"parts": map[string]any{"text": "Can we meet?"}})
	m := loaded(t, client)
	m.full = nil
	m.ag, _ = composer(t)
	m, cmd := pressCmd(t, m, "r")
	if rowOf(m, "[2] Reply") != 2 {
		t.Fatalf("until it loads the editor has the full height:\n%s", screen(m))
	}
	for _, msg := range runAll(t, cmd) {
		m, _ = update(m, msg)
	}
	if rowOf(m, "Original") != 2 || !strings.Contains(screen(m), "Can we meet?") {
		t.Fatalf("loaded original on top:\n%s", screen(m))
	}
}

func TestComposeOriginalMissingKeepsFullHeight(t *testing.T) {
	m := loaded(t, nil) // no hub: the original can't be read
	m.ag, _ = composer(t, agent.Revision{Body: "Sure.", Note: "done"})
	m, cmd := pressCmd(t, m, "r")
	m, _ = update(m, run(t, cmd))
	if rowOf(m, "Original") >= 0 || rowOf(m, "[2] Reply") != 2 {
		t.Fatalf("without the original the editor has the full height:\n%s", screen(m))
	}
	m = instruct(t, m, "say yes")
	if m.draft.Body != "Sure." || !strings.Contains(screen(m), "Sure.") {
		t.Fatalf("composing still works: %q", m.draft.Body)
	}
}

func TestLateOriginalIgnoredForAnotherDraft(t *testing.T) {
	m := loaded(t, nil)
	m.ag, _ = composer(t)
	m, _ = update(m, draftMsg{d: tb.Draft{Kind: tb.Reply, ReplyTo: 1, Body: "a"}})
	gen := m.draftGen
	m, _ = update(m, originalMsg{gen: gen + 1, x: tb.FullMessage{Message: testInbox()[0]}})
	if rowOf(m, "Original") >= 0 {
		t.Fatalf("an original loaded for another draft showed:\n%s", screen(m))
	}
}
