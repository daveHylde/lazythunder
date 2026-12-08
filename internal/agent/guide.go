package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// guideSections are the reply guide's named sections in file order, each with
// its built-in default. A section in the user's reply-guide.md replaces the
// default; a section missing from it keeps the default.
var guideSections = []struct{ name, text string }{
	{"general", `Language: write in the language of the email you reply to (or of the user's instruction for a new email); the greeting and closing too.
No fluff, no filler, no repeating the question back.
Do not invent facts, dates, prices or promises the user did not give; if something is missing, leave a clear [placeholder].
Never add a subject line or quoted text.
End with the signoff of the identity the email is sent from.`},
	{"tone formal", `Greeting "Dear Ms./Mr. <last name>,", closing "Kind regards,".
Full sentences, no contractions, no emoji; the polite form (Sie/vous) where the language has one.`},
	{"tone neutral", `Greeting "Hello <first name>,", closing "Best regards,".
Polite, plain and to the point.`},
	{"tone casual", `Greeting "Hi <first name>,", closing "Best,".
Relaxed; contractions are fine; short sentences.`},
	{"tone friendly", `Greeting "Hi <first name>!", closing "Cheers," or "Warm wishes,".
Warm, with a personal touch; light enthusiasm is fine; no emoji.`},
	{"length short", `Greeting.
Body: 1–3 sentences in one paragraph.
No intro or outro.
Signoff.`},
	{"length medium", `Greeting.
Optional intro: one or two sentences (thanks or context).
Body: 2–4 short paragraphs, one per point; each point gets the sentences it needs to be answered fully.
Optional outro: one sentence (next step or offer).
Signoff.`},
	{"length long", `Greeting.
Optional intro: 1–2 sentences.
Body: several paragraphs, one per point; lists allowed.
Optional outro: next steps or a call to action.
Signoff.`},
}

// lengthRule tells the model how to pick the length template.
const lengthRule = `Length: every email is built from parts. Greeting, body and signoff are always there; intro and outro are optional, used only when they add something. Pick the length, then follow its template:
1. Classify the incoming email's body (ignore quoted text and signature) as short, medium or long.
2. Move it one step towards the length bias of the identity the email is sent from: long with bias short gives medium; short with bias long gives medium; medium with bias short gives short; equal to the bias stays the same.
3. A new email or a forward uses the bias directly.
4. An explicit length instruction from the user (in chat or a revision) always wins.`

// Guide is the reply guide: section name → text, the user's or the default.
type Guide map[string]string

// defaultReplyGuide is written to ~/.config/lazythunder/reply-guide.md on
// first use; the user edits that file to change how emails are written.
func defaultReplyGuide() string {
	var b strings.Builder
	b.WriteString(`# How the assistant writes emails
# (lines starting with # are ignored; edit freely)
# Each [section] has a built-in default: delete a section to use it.
# Text above the first [section] is ignored.
`)
	for _, s := range guideSections {
		fmt.Fprintf(&b, "\n[%s]\n%s\n", s.name, s.text)
	}
	return b.String()
}

var sectionHeader = regexp.MustCompile(`^\[\s*([a-zA-Z]+(?:\s+[a-zA-Z]+)*)\s*\]$`)

// LoadGuide returns the reply guide, creating the default file if missing.
func LoadGuide() Guide {
	g := Guide{}
	for _, s := range guideSections {
		g[s.name] = s.text
	}
	path, err := configPath("reply-guide.md")
	if err != nil {
		return g
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if os.MkdirAll(filepath.Dir(path), 0o755) == nil {
			os.WriteFile(path, []byte(defaultReplyGuide()), 0o644)
		}
		return g
	}
	name, text := "", map[string][]string{}
	for _, l := range strings.Split(string(b), "\n") {
		if m := sectionHeader.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
			name = strings.ToLower(strings.Join(strings.Fields(m[1]), " "))
		} else if name != "" {
			text[name] = append(text[name], l)
		}
	}
	for n, lines := range text {
		if s := stripComments(strings.Join(lines, "\n")); s != "" {
			g[n] = s
		}
	}
	return g
}

// styleGuide is the part of the prompt that says how to write an email sent
// with writing style s: the general rules, the tone, then the length.
func (g Guide) styleGuide(s Style) string {
	return g["general"] + "\n\n" + g.tone(s.Tone) + "\n\nLength bias: " + s.Length + "\n" + g.lengths()
}

// lengths is the length rule and the length templates, labelled for the prompt.
func (g Guide) lengths() string {
	var b strings.Builder
	b.WriteString(lengthRule)
	for _, l := range Lengths {
		fmt.Fprintf(&b, "\n\nLength %s:\n%s", l, g["length "+l])
	}
	return b.String()
}

// tone is tone t's section, labelled for the prompt.
func (g Guide) tone(t string) string {
	return fmt.Sprintf("Tone %s:\n%s", t, g["tone "+t])
}

func stripComments(s string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "#") {
			out = append(out, l)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
