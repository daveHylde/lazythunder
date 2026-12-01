package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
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

// readStyles reads identities.json at path: identity email → style, as
// written. A missing file is empty.
func readStyles(path string) (map[string]json.RawMessage, error) {
	m := map[string]json.RawMessage{}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	return m, err
}

// loadStyles reads identities.json; a missing or unreadable file is empty.
func loadStyles() map[string]json.RawMessage {
	if path, err := configPath("identities.json"); err == nil {
		if m, err := readStyles(path); err == nil {
			return m
		}
	}
	return map[string]json.RawMessage{}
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
// identities.json, replacing its entry and that of was (the email it had
// before, "" for none) in any case, and keeping the others. It never
// overwrites a file it cannot read.
func SaveStyle(was, email string, s Style) error {
	path, err := configPath("identities.json")
	if err != nil {
		return err
	}
	m, err := readStyles(path)
	if err != nil {
		return fmt.Errorf("identities.json: %w", err)
	}
	for k := range m {
		if strings.EqualFold(k, email) || was != "" && strings.EqualFold(k, was) {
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
	// Written to a temp file renamed over the old one, so a crash never leaves it half written.
	f, err := os.CreateTemp(filepath.Dir(path), "identities-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(b, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	return err
}

// signoff tells the model how an email sent from identity id ends: the tone's
// closing phrase, then id's plain-text signature copied exactly. An HTML or
// empty signature is never pasted: the first name from id's name stands in,
// and with no name either the closing phrase ends it.
func signoff(id tb.Identity) string {
	if sig := strings.Trim(id.Signature, "\r\n"); strings.TrimSpace(sig) != "" && !id.SignatureIsHTML {
		return "Signoff: the tone's closing phrase, then on the next lines this signature, copied exactly (every line, character for character, nothing added):\n<<<\n" + sig + "\n>>>"
	}
	first, _, _ := strings.Cut(strings.TrimSpace(id.Name), " ")
	if first == "" {
		return "Signoff: the tone's closing phrase, with no name or signature after it"
	}
	return "Signoff: the tone's closing phrase, then on the next line my first name: " + first
}

// loadAccounts returns the user's accounts, loaded once: an error is retried
// next time.
func (a *Agent) loadAccounts(ctx context.Context) ([]tb.Account, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.accounts == nil {
		if a.TB == nil {
			return nil, errors.New("no Thunderbird connection")
		}
		accts, err := a.TB.Accounts(ctx)
		if err != nil {
			return nil, err
		}
		a.accounts = accts
	}
	return a.accounts, nil
}

// identity is the identity with this email (any case), the zero Identity
// when there is none or the accounts cannot be loaded (the sign-off falls back).
func (a *Agent) identity(ctx context.Context, email string) tb.Identity {
	accts, _ := a.loadAccounts(ctx)
	for _, ac := range accts {
		for _, id := range ac.Identities {
			if strings.EqualFold(id.Email, email) {
				return id
			}
		}
	}
	return tb.Identity{}
}
