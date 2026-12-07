// Package contacts looks up mail addresses in a Thunderbird profile: its
// address books (abook*.sqlite), collected addresses (history.sqlite) and the
// people in its message index (gloda), ranked by how often they are used.
package contacts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	_ "modernc.org/sqlite"
)

// Contact is one address. Score ranks it: Thunderbird's popularity counts
// plus a bonus for being in an address book.
type Contact struct {
	Name, Email string
	Score       int
}

// String is the address as a To: line takes it, e.g. `Kari Nordmann <kari@x.no>`.
// Names stay unencoded (Thunderbird encodes them when sending); a name with
// list or address punctuation is quoted.
func (c Contact) String() string {
	if c.Name == "" || strings.EqualFold(c.Name, c.Email) {
		return c.Email
	}
	name := c.Name
	if strings.ContainsAny(name, `,;:<>@()[]"\`) {
		name = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(name) + `"`
	}
	return name + " <" + c.Email + ">"
}

const bookBonus = 10 // a saved contact beats a stranger who once mailed you

// Load reads every source in profile dir. A source that is missing or
// unreadable is skipped; the error is reported only when none could be read.
func Load(ctx context.Context, dir string) ([]Contact, error) {
	by := map[string]*Contact{}
	add := func(name, email string, score int, book bool) {
		email = strings.TrimSpace(email)
		if !strings.Contains(email, "@") {
			return
		}
		k := strings.ToLower(email)
		c := by[k]
		if c == nil {
			c = &Contact{Email: email}
			by[k] = c
		}
		name = strings.TrimSpace(strings.Trim(strings.TrimSpace(name), `"'`))
		if name != "" && (c.Name == "" || book) {
			c.Name = name // an address book name wins over a header's
		}
		c.Score += score
		if book {
			c.Score += bookBonus
		}
	}
	books, _ := filepath.Glob(filepath.Join(dir, "abook*.sqlite"))
	var read int
	var firstErr error
	note := func(err error) {
		if err == nil {
			read++
		} else if firstErr == nil {
			firstErr = err
		}
	}
	for _, p := range books {
		note(readBook(ctx, p, true, add))
	}
	note(readBook(ctx, filepath.Join(dir, "history.sqlite"), false, add))
	note(readGloda(ctx, filepath.Join(dir, "global-messages-db.sqlite"), add))
	if read == 0 && firstErr != nil {
		return nil, firstErr
	}
	out := make([]Contact, 0, len(by))
	for _, c := range by {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return strings.ToLower(out[i].Email) < strings.ToLower(out[j].Email)
	})
	return out, nil
}

// open opens gloda read-only without taking Thunderbird's lock.
func open(path string) (*sql.DB, error) {
	return sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1"}).String())
}

// snapshot copies a WAL database with its -wal file to a temporary directory:
// Thunderbird keeps recent writes (new collected addresses) in the WAL, which
// an immutable open ignores, and holds the lock a normal open would need.
// The files are small, unlike gloda's.
func snapshot(path string) (string, error) {
	dir, err := os.MkdirTemp("", "lazythunder-contacts-*")
	if err != nil {
		return "", err
	}
	dst := filepath.Join(dir, filepath.Base(path))
	for _, suffix := range []string{"", "-wal"} {
		b, err := os.ReadFile(path + suffix)
		if err == nil {
			err = os.WriteFile(dst+suffix, b, 0o600)
		} else if suffix != "" && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			os.RemoveAll(dir)
			return "", err
		}
	}
	return dst, nil
}

// readBook reads an address book: one card per id in properties, with the
// address in PrimaryEmail/SecondEmail or, for CardDAV books, only in _vCard.
func readBook(ctx context.Context, path string, book bool, add func(string, string, int, bool)) error {
	snap, err := snapshot(path)
	if err != nil {
		return err
	}
	defer os.RemoveAll(filepath.Dir(snap))
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: snap}).String())
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT card, name, value FROM properties
		WHERE name IN ('DisplayName', 'FirstName', 'LastName', 'PrimaryEmail', 'SecondEmail', 'PopularityIndex', '_vCard')`)
	if err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	defer rows.Close()
	cards := map[string]map[string]string{}
	var order []string
	for rows.Next() {
		var card, name string
		var value sql.NullString
		if err := rows.Scan(&card, &name, &value); err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		if cards[card] == nil {
			cards[card] = map[string]string{}
			order = append(order, card)
		}
		cards[card][name] = value.String
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	for _, id := range order {
		p := cards[id]
		name := p["DisplayName"]
		if name == "" {
			name = strings.TrimSpace(p["FirstName"] + " " + p["LastName"])
		}
		emails := []string{p["PrimaryEmail"], p["SecondEmail"]}
		if v := p["_vCard"]; v != "" {
			fn, vEmails := parseVCard(v)
			if name == "" {
				name = fn
			}
			emails = append(emails, vEmails...)
		}
		pop, _ := strconv.Atoi(p["PopularityIndex"])
		seen := map[string]bool{}
		for _, e := range emails {
			if k := strings.ToLower(strings.TrimSpace(e)); k != "" && !seen[k] {
				seen[k] = true
				add(name, e, pop, book)
			}
		}
	}
	return nil
}

// parseVCard returns a vCard's FN and EMAIL values.
func parseVCard(v string) (fn string, emails []string) {
	v = strings.ReplaceAll(v, "\r\n", "\n")
	v = strings.NewReplacer("\n ", "", "\n\t", "").Replace(v) // unfold
	for _, l := range strings.Split(v, "\n") {
		k, val, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		prop, _, _ := strings.Cut(k, ";")
		if i := strings.LastIndex(prop, "."); i >= 0 { // group prefix, e.g. item1.EMAIL
			prop = prop[i+1:]
		}
		val = strings.NewReplacer(`\,`, ",", `\;`, ";", `\\`, `\`).Replace(strings.TrimSpace(val))
		switch strings.ToUpper(prop) {
		case "FN":
			fn = val
		case "EMAIL":
			emails = append(emails, strings.TrimPrefix(strings.TrimPrefix(val, "mailto:"), "MAILTO:"))
		}
	}
	return fn, emails
}

// readGloda reads the people gloda saw in mail, with the popularity it
// counts as you write to them.
func readGloda(ctx context.Context, path string, add func(string, string, int, bool)) error {
	db, err := open(path)
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT c.name, i.value, c.popularity FROM identities i
		JOIN contacts c ON c.id = i.contactID WHERE i.kind = 'email'`)
	if err != nil {
		return fmt.Errorf("gloda contacts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name, email sql.NullString
		var pop sql.NullInt64
		if err := rows.Scan(&name, &email, &pop); err != nil {
			return fmt.Errorf("gloda contacts: %w", err)
		}
		add(name.String, email.String, int(pop.Int64), false)
	}
	return rows.Err()
}

// Match returns up to limit contacts (0: all) where every word of query
// occurs, case-insensitively, in the name or address. Contacts with a word
// starting the name, a name part or the address come first; Load's order
// ranks the rest.
func Match(cs []Contact, query string, limit int) []Contact {
	words := strings.Fields(strings.ToLower(query))
	var prefix, other []Contact
	for _, c := range cs {
		hay := strings.ToLower(c.Name + " " + c.Email)
		ok, starts := true, false
		for _, w := range words {
			if !strings.Contains(hay, w) {
				ok = false
				break
			}
			starts = starts || wordStart(hay, w)
		}
		if !ok {
			continue
		}
		if starts || len(words) == 0 {
			prefix = append(prefix, c)
		} else {
			other = append(other, c)
		}
	}
	out := append(prefix, other...)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// wordStart reports whether w occurs in hay at the start of a word.
func wordStart(hay, w string) bool {
	for i := 0; ; {
		j := strings.Index(hay[i:], w)
		if j < 0 {
			return false
		}
		j += i
		if j == 0 || strings.ContainsRune(" .-_<@\"'", rune(hay[j-1])) {
			return true
		}
		i = j + 1
	}
}
