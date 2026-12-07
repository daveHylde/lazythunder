package ui

// Compose mode: the draft on the left (always the current version), and an
// agent column for this draft on the right: what you asked, short ✦ notes on
// what changed, and an input box that grows with what you type. Every message
// writes or revises the draft.

import (
	"fmt"
	"net/mail"
	"strings"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/daveHylde/lazythunder/internal/agent"
	"github.com/daveHylde/lazythunder/internal/render"
	"github.com/daveHylde/lazythunder/internal/tb"
)

type (
	// revisedMsg is the agent's new version of the draft that was open at gen.
	revisedMsg struct {
		gen int
		ask string
		r   agent.Revision
		err error
	}
	// originalMsg is the message the draft opened at gen answers, read from the hub.
	originalMsg struct {
		gen int
		x   tb.FullMessage
		err error
	}
	// replyHeadersMsg has the headers of the message the reply opened at gen answers.
	replyHeadersMsg struct {
		gen int
		h   mail.Header
		err error
	}
	saveDraftMsg struct{ gen int } // "Save to Drafts?" answered y
	discardMsg   struct{ gen int } // … answered n
)

// editedByHand stands in the draft's instruction history for an $EDITOR edit.
const editedByHand = "(I edited the draft by hand)"

// openDraft opens compose mode for d. A draft that already has a body (the
// assistant's) is v1; an empty one waits for the gist in the input. note is
// the agent's style note for it, if any. A reply or forward shows the
// message it answers above the draft; the command reads it when it isn't the
// open one.
func (m Model) openDraft(d tb.Draft, note string) (Model, tea.Cmd) {
	m.draft, m.draftCtx, m.draftFile, m.mode = &d, m.contextFor(d), "", mDraft
	m.draftGen++
	m.draftUndo, m.draftAsks, m.draftChat, m.revising, m.draftTop, m.draftBase = nil, nil, nil, false, 0, 0
	m.draftOrig, m.draftOrigTop = nil, 0
	var load tea.Cmd
	if d.Kind != tb.NewMail {
		if m.full != nil && m.full.ID == d.ReplyTo {
			x := *m.full
			m.draftOrig = &x
		} else {
			c, ctx, gen := m.c, m.ctx, m.draftGen
			load = func() tea.Msg {
				x, err := c.Read(ctx, d.ReplyTo)
				return originalMsg{gen, x, err}
			}
		}
	}
	m.renderOriginal()
	m.draftNote = note
	if strings.TrimSpace(d.Body) != "" {
		m.draftBase = 1
		m.draftChat = []string{"✦ drafted by the assistant (v1)"}
	}
	m.compose = newComposeInput()
	if m.ag.Enabled() {
		m.compose.Placeholder = map[bool]string{true: `what should it say? e.g. "yes, friday works"`,
			false: `how should it change? e.g. "shorter", "in English"`}[m.draftBase == 0]
		m.compose.Focus()
	}
	m.fitCompose()
	return m, load
}

// setOriginal shows a read original above the draft it was read for; without
// it the draft keeps the full height.
func (m Model) setOriginal(msg originalMsg) Model {
	if msg.gen != m.draftGen || m.draft == nil || msg.err != nil {
		return m
	}
	m.draftOrig, m.draftOrigTop = &msg.x, 0
	m.renderOriginal()
	return m
}

// renderOriginal caches the original's lines at the draft column's width.
func (m *Model) renderOriginal() {
	m.draftOrigLines = nil
	x := m.draftOrig
	if x == nil {
		return
	}
	_, dw, _, _, _ := m.splitLayout()
	w := max(1, dw-2)
	var b strings.Builder
	hdr := func(k, v string) {
		if v != "" {
			b.WriteString(ansi.Wrap(dim.Render(k+": ")+render.Sanitize(v), w, "") + "\n")
		}
	}
	hdr("From", x.Author)
	if !x.Date.IsZero() {
		hdr("Date", x.Date.Local().Format("Mon 2006-01-02 15:04"))
	}
	hdr("Subject", x.Subject)
	b.WriteString(dim.Render(strings.Repeat("─", w)) + "\n")
	b.WriteString(render.Body(x.Parts.Text, x.Parts.HTML, render.Opts{Width: min(w, maxTextWidth), Styled: true, PreferHTML: true}))
	m.draftOrigLines = strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
}

// composeEOB marks the unused rows of a textarea, so composeRows can count the used ones.
const composeEOB = '\uE000'

// newComposeInput is the instruction box: it wraps long text and takes
// several lines (alt+enter or ctrl+j for a newline; enter sends).
func newComposeInput() textarea.Model {
	in := textarea.New()
	in.ShowLineNumbers, in.CharLimit = false, 0
	in.SetPromptFunc(2, func(row int) string { return map[bool]string{true: "> ", false: "  "}[row == 0] })
	in.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("alt+enter", "ctrl+j"))
	in.FocusedStyle.CursorLine, in.BlurredStyle.CursorLine = lipgloss.NewStyle(), lipgloss.NewStyle()
	in.Cursor.SetMode(cursor.CursorStatic) // no blink ticks to start
	return in
}

// composeLimit sizes the input's width to the agent column and returns the
// most rows it may take: half the column.
func (m *Model) composeLimit() int {
	_, _, _, aw, ah := m.splitLayout()
	m.compose.SetWidth(max(3, aw-2))
	return max(1, (ah-3)/2)
}

// fitCompose sizes the input to its text, up to composeLimit rows.
func (m *Model) fitCompose() {
	limit, rows := m.composeLimit(), composeRows(m.compose)
	m.compose.SetHeight(min(limit, rows))
	// Text that fits shows from its first row, even if the input had scrolled
	// while it was longer; the wheel is the only way to move its viewport.
	for i := 0; rows <= limit && i < 100 && !strings.HasPrefix(ansi.Strip(m.compose.View()), "> "); i++ {
		m.compose, _ = m.compose.Update(tea.MouseMsg{Button: tea.MouseButtonWheelUp, Action: tea.MouseActionPress})
	}
}

// composeRows is how many rows in shows, wrapped, when not limited in height.
func composeRows(in textarea.Model) int {
	t := textarea.New() // a copy would share in's viewport
	t.ShowLineNumbers, t.CharLimit, t.Prompt, t.Placeholder = false, 0, "> ", in.Placeholder
	t.EndOfBufferCharacter = composeEOB
	t.SetWidth(in.Width() + 2)
	t.SetHeight(t.MaxHeight)
	t.SetValue(in.Value())
	n := 0
	for _, l := range strings.Split(t.View(), "\n") {
		if !strings.ContainsRune(l, composeEOB) {
			n++
		}
	}
	return max(1, n)
}

// startReply composes reply d and reads the headers of the message it
// answers, to fill in the recipients Thunderbird would pick (prefillReply).
// Without AI the editor opens once they are in.
func (m Model) startReply(d tb.Draft) (tea.Model, tea.Cmd) {
	m, load := m.openDraft(d, "")
	m.awaitRcpts = true
	c, ctx, gen := m.c, m.ctx, m.draftGen
	return m, tea.Batch(load, func() tea.Msg {
		h, err := c.Headers(ctx, d.ReplyTo)
		return replyHeadersMsg{gen, h, err}
	})
}

// prefillReply fills in the open reply's recipients. Unreadable headers
// leave To empty: Thunderbird then picks the recipients when it is sent.
func (m Model) prefillReply(msg replyHeadersMsg) (tea.Model, tea.Cmd) {
	if msg.gen != m.draftGen || m.draft == nil || !m.awaitRcpts {
		return m, nil
	}
	if msg.err == nil && len(m.accounts) > 0 { // without them our own address would land in To
		var own []string
		for _, a := range m.accounts {
			for _, id := range a.Identities {
				own = append(own, id.Email)
			}
		}
		d := *m.draft
		d.To, d.Cc = tb.ReplyRecipients(msg.h, d.Kind == tb.ReplyAll, own)
		m.draft = &d
	}
	if !m.ag.Enabled() {
		return m, m.edit() // clears awaitRcpts
	}
	m.awaitRcpts = false
	return m, nil
}

// startCompose opens compose mode; without AI it goes straight to $EDITOR.
func (m Model) startCompose(d tb.Draft) (tea.Model, tea.Cmd) {
	m, load := m.openDraft(d, "")
	if !m.ag.Enabled() {
		return m, tea.Batch(load, m.edit())
	}
	return m, load
}

// version is the draft's version number; 0 while nothing is written.
func (m Model) version() int { return m.draftBase + len(m.draftUndo) }

func (m Model) keyDraft(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.draft == nil {
		m.mode = mNormal
		return m, nil
	}
	if m.submitting {
		m.status = "still saving…"
		return m, nil
	}
	s, ai := k.String(), m.ag.Enabled()
	if !ai { // no input to type into: the plain letters work too
		switch s {
		case "e":
			s = "ctrl+e"
		case "u":
			s = "ctrl+z"
		}
	}
	switch s {
	case "ctrl+s":
		return m.submitDraft(true)
	case "ctrl+d":
		return m.submitDraft(false)
	case "ctrl+e":
		if m.revising {
			m.status = "still writing… (wait for it)"
			return m, nil
		}
		return m, m.edit()
	case "ctrl+z":
		return m.undoRevision()
	case "esc":
		return m.closePrompt()
	case "pgup":
		m.draftTop = max(0, m.draftTop-10)
		return m, nil
	case "pgdown":
		m.draftTop = min(m.draftTop+10, m.draftMaxTop())
		return m, nil
	case "alt+up":
		m.draftOrigTop = max(0, m.draftOrigTop-10)
		return m, nil
	case "alt+down":
		m.draftOrigTop = min(m.draftOrigTop+10, m.origMaxTop())
		return m, nil
	case "enter":
		if v := strings.TrimSpace(m.compose.Value()); ai && v != "" {
			return m.revise(v)
		}
		return m, nil
	}
	if !ai {
		return m, nil
	}
	var cmd tea.Cmd
	m.compose.SetHeight(m.composeLimit()) // scroll within the most rows it may take
	m.compose, cmd = m.compose.Update(k)
	m.fitCompose()
	return m, cmd
}

// submitDraft saves (ctrl+d) or, after a y/n, sends (ctrl+s) the draft.
func (m Model) submitDraft(send bool) (tea.Model, tea.Cmd) {
	switch {
	case m.revising:
		m.status = "still writing… (wait, or esc to close)"
		return m, nil
	case m.draftFile != "":
		m.err = "fix the draft first (ctrl+e to edit)"
		return m, nil
	}
	d := *m.draft
	if err := validDraft(d); err != nil {
		m.err = "draft: " + err.Error() + " (ctrl+e to edit)"
		return m, nil
	}
	c, ctx := m.c, m.ctx
	submit := func() tea.Msg { return submittedMsg{send, c.Submit(ctx, d, send)} }
	if !send {
		m.submitting, m.status = true, "saving draft…"
		return m, submit
	}
	m.confirm = &confirmation{text: "Send this message now?", onYes: tea.Sequence(
		func() tea.Msg { return sendingMsg{} }, submit)}
	m.mode = mConfirm
	return m, nil
}

// closePrompt asks whether to keep the draft; an empty one just closes.
func (m Model) closePrompt() (tea.Model, tea.Cmd) {
	if strings.TrimSpace(m.draft.Body) == "" && m.draftFile == "" {
		m, cmd := m.closeDraft()
		if m.draft == nil {
			m.status = "draft discarded"
		}
		return m, cmd
	}
	gen := m.draftGen
	m.confirm = &confirmation{text: "Save to Drafts? y save · n discard · esc keep writing",
		onYes: func() tea.Msg { return saveDraftMsg{gen} }, onNo: func() tea.Msg { return discardMsg{gen} }}
	m.mode = mConfirm
	return m, nil
}

// revise writes (v1) or rewrites the open draft with the agent. The call is
// stateless: it carries the original message, this draft's earlier
// instructions and the current draft.
func (m Model) revise(instruction string) (tea.Model, tea.Cmd) {
	switch {
	case m.revising:
		m.status = "still writing… (send it when this one is done)"
		return m, nil
	case m.draftFile != "":
		m.err = "fix the draft first (ctrl+e to edit)"
		return m, nil
	}
	d := *m.draft
	history := append([]string(nil), m.draftAsks...)
	m.compose.SetValue("")
	m.fitCompose()
	m.revising, m.err, m.status = true, "", ""
	m.draftChat = append(m.draftChat, "you: "+instruction)
	ag, c, ctx, gen := m.ag, m.c, m.ctx, m.draftGen
	var open *tb.FullMessage
	if m.full != nil && m.full.ID == d.ReplyTo {
		open = m.full
	}
	return m, func() tea.Msg {
		original := ""
		if d.Kind != tb.NewMail {
			src := open
			if src == nil {
				if x, err := c.Read(ctx, d.ReplyTo); err == nil {
					src = &x
				}
			}
			if src != nil { // shortcut: without the original the draft is written on its own
				original = fmt.Sprintf("From: %s\nSubject: %s\n\n%s", src.Author, src.Subject,
					render.Body(src.Parts.Text, src.Parts.HTML, render.Opts{Width: 100, StripQuotes: true}))
			}
		}
		r, err := ag.ReviseDraft(ctx, d, original, history, instruction)
		return revisedMsg{gen, instruction, r, err}
	}
}

// applyRevision makes the agent's version current, keeping the old one for undo.
func (m Model) applyRevision(msg revisedMsg) (tea.Model, tea.Cmd) {
	if msg.gen != m.draftGen || m.draft == nil {
		return m, nil // that draft is gone
	}
	m.revising = false
	if msg.err != nil {
		m.err = "writing: " + msg.err.Error()
		m.draftChat = append(m.draftChat, "✦ failed: "+msg.err.Error())
		return m, nil
	}
	d := *m.draft
	m.draftUndo, m.draftAsks = append(m.draftUndo, d), append(m.draftAsks, msg.ask)
	if d.Kind == tb.NewMail || d.Kind == tb.Forward { // a reply's recipients may have been filled in meanwhile
		d.Subject, d.To, d.Cc = msg.r.Subject, msg.r.To, msg.r.Cc
	}
	d.Body = msg.r.Body
	m.draft, m.draftNote = &d, msg.r.Note
	m.draftChat = append(m.draftChat, fmt.Sprintf("✦ %s (v%d)", msg.r.Note, m.version()))
	if m.compose.Placeholder != "" {
		m.compose.Placeholder = `how should it change? e.g. "shorter", "in English"`
		m.fitCompose()
	}
	return m, nil
}

// undoRevision restores the version before the last revision or edit.
func (m Model) undoRevision() (tea.Model, tea.Cmd) {
	n := len(m.draftUndo)
	switch {
	case m.revising:
		m.status = "still writing… (wait for it)"
		return m, nil
	case m.draftFile != "":
		m.err = "fix the draft first (ctrl+e to edit)"
		return m, nil
	case n == 0:
		m.status = "nothing to undo"
		return m, nil
	}
	prev := m.draftUndo[n-1]
	m.draft, m.draftUndo, m.draftAsks = &prev, m.draftUndo[:n-1], m.draftAsks[:n-1]
	note := fmt.Sprintf("✦ back to v%d", m.version())
	if m.version() == 0 {
		note = "✦ back to an empty draft"
	}
	m.draftChat = append(m.draftChat, note)
	return m, nil
}

// splitLayout sizes the two-column screens (compose: draft + agent;
// Assistant: conversation + Found): side by side when the terminal is wide
// enough, else the main panel on top and the side panel below.
func (m Model) splitLayout() (side bool, dw, dh, aw, ah int) {
	h := m.h - 2 // tab bar and status line
	if m.w >= 90 {
		aw = min(60, m.w*2/5)
		return true, m.w - aw, h, aw, h
	}
	ah = max(6, h/3)
	return false, m.w, h - ah, m.w, ah
}

// draftColumn splits the draft column's height: the original on top (oh
// rows, 0 without one) and the draft below (dh rows).
func (m Model) draftColumn() (dw, oh, dh int) {
	_, dw, h, _, _ := m.splitLayout()
	if m.draftOrig == nil {
		return dw, 0, h
	}
	return dw, h / 2, h - h/2
}

func (m Model) draftMaxTop() int {
	dw, _, dh := m.draftColumn()
	return max(0, len(m.draftLines(dw-2))-(dh-3))
}

func (m Model) origMaxTop() int {
	_, oh, _ := m.draftColumn()
	return max(0, len(m.draftOrigLines)-(oh-3))
}

func (m Model) viewCompose() string {
	side, _, _, aw, ah := m.splitLayout()
	dw, oh, dh := m.draftColumn()
	title := "[2] " + kindName(m.draft.Kind)
	if v := m.version(); v > 0 {
		title += fmt.Sprintf(" · v%d", v)
	}
	lines := m.draftLines(dw - 2)
	draft := panel(title, lines[min(m.draftTop, max(0, len(lines)-(dh-3))):], dw, dh, true)
	if oh > 0 {
		orig := m.draftOrigLines[min(m.draftOrigTop, m.origMaxTop()):]
		draft = panel("Original", orig, dw, oh, false) + "\n" + draft
	}
	atitle := "✦ " + m.model()
	if m.revising {
		atitle += " · writing…"
	}
	chat := panel(atitle, m.composeChatLines(aw-2, ah-3), aw, ah, m.ag.Enabled())
	if side {
		return lipgloss.JoinHorizontal(lipgloss.Top, draft, chat)
	}
	return draft + "\n" + chat
}

// composeChatLines is the end of this draft's conversation with the input
// box on the bottom rows and the style note boxed right above it.
func (m Model) composeChatLines(w, rows int) []string {
	var chat []string
	for _, c := range m.draftChat {
		l := render.Text(c, w)
		if strings.HasPrefix(c, "✦") {
			l = dim.Render(l)
		}
		chat = append(chat, strings.Split(l, "\n")...)
	}
	if m.revising {
		chat = append(chat, dim.Render("✦ writing…"))
	}
	in := []string{dim.Render("AI is off · e opens your editor")}
	if m.ag.Enabled() {
		in = strings.Split(m.compose.View(), "\n")
	}
	if box := noteBox(m.draftNote, w); len(box)+len(in) <= rows {
		in = append(box, in...)
	}
	room := max(0, rows-len(in))
	chat = chat[max(0, len(chat)-room):]
	for len(chat) < room {
		chat = append(chat, "")
	}
	return append(chat, in...)
}

// noteBox is the agent's style note boxed to width w, nil when there is none.
func noteBox(note string, w int) []string {
	if note == "" {
		return nil
	}
	return strings.Split(lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("8")).
		Width(w-2).Render(render.Text(note, w-2)), "\n")
}

// composeHint is the status line's key hint in compose mode.
func (m Model) composeHint() string {
	keys := "ctrl+z undo · ctrl+e editor"
	if !m.ag.Enabled() {
		keys = "u undo · e editor"
	}
	hint := keys + " · ctrl+s send · ctrl+d save draft · esc close"
	if v := m.version(); v > 0 {
		hint = fmt.Sprintf("v%d · %s", v, hint)
	}
	return hint
}
