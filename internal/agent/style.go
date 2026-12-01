package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/daveHylde/lazythunder/internal/tb"
)

// Tones and length biases a writing style can have.
var (
	Tones   = []string{"formal", "neutral", "casual", "friendly"}
	Lengths = []string{"short", "medium", "long"}
)

// Style is an identity's writing style: its tone and length bias.
type Style struct {
	Tone   string `json:"tone,omitempty"`
	Length string `json:"length,omitempty"`
}

// DefaultStyle applies to an identity with no (valid) style configured.
var DefaultStyle = Style{Tone: "friendly", Length: "medium"}

// configPath is the path of a file in lazythunder's user config dir.
func configPath(name string) (string, error) {
	dir, err := os.UserConfigDir()
	return filepath.Join(dir, "lazythunder", name), err
}

// loadStyles reads identities.json: identity email → style, as written.
// A missing or unreadable file is empty.
func loadStyles() map[string]json.RawMessage {
	m := map[string]json.RawMessage{}
	if path, err := configPath("identities.json"); err == nil {
		if b, err := os.ReadFile(path); err == nil {
			json.Unmarshal(b, &m)
		}
	}
	return m
}

// StyleFor returns the effective writing style of the identity with this
// email: the one in identities.json (email matched in any case), with the
// default for anything missing or invalid. It never fails.
func StyleFor(email string) Style {
	s := DefaultStyle
	for k, raw := range loadStyles() {
		if !strings.EqualFold(k, email) {
			continue
		}
		var f struct{ Tone, Length any }
		json.Unmarshal(raw, &f)
		if v, ok := f.Tone.(string); ok && slices.Contains(Tones, v) {
			s.Tone = v
		}
		if v, ok := f.Length.(string); ok && slices.Contains(Lengths, v) {
			s.Length = v
		}
	}
	return s
}

// SaveStyle stores the writing style of the identity with this email in
// identities.json, replacing its entry in any case and keeping the others.
func SaveStyle(email string, s Style) error {
	path, err := configPath("identities.json")
	if err != nil {
		return err
	}
	m := loadStyles()
	for k := range m {
		if strings.EqualFold(k, email) {
			delete(m, k)
		}
	}
	m[email], _ = json.Marshal(s)
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// signoff tells the model how an email sent from identity id ends: the tone's
// closing phrase, then id's plain-text signature copied exactly. An HTML or
// empty signature is never pasted: the first name from id's name stands in.
func signoff(id tb.Identity) string {
	if sig := strings.Trim(id.Signature, "\r\n"); strings.TrimSpace(sig) != "" && !id.SignatureIsHTML {
		return "Signoff: the tone's closing phrase, then on the next lines this signature, copied exactly (every line, character for character, nothing added):\n<<<\n" + sig + "\n>>>"
	}
	first, _, _ := strings.Cut(strings.TrimSpace(id.Name), " ")
	return "Signoff: the tone's closing phrase, then on the next line my first name: " + first
}

// identity is the identity with this email (any case), the zero Identity
// when there is none. The accounts are loaded once.
func (a *Agent) identity(ctx context.Context, email string) tb.Identity {
	if a.accounts == nil && a.TB != nil {
		a.accounts, _ = a.TB.Accounts(ctx) // unreachable: retried next time; the sign-off falls back
	}
	for _, ac := range a.accounts {
		for _, id := range ac.Identities {
			if strings.EqualFold(id.Email, email) {
				return id
			}
		}
	}
	return tb.Identity{}
}
