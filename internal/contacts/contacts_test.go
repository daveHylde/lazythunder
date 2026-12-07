package contacts

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func mkdb(t *testing.T, path string, stmts ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

const book = `CREATE TABLE properties (card TEXT, name TEXT, value TEXT)`

func TestLoadMergesSources(t *testing.T) {
	dir := t.TempDir()
	mkdb(t, filepath.Join(dir, "abook.sqlite"), book,
		`INSERT INTO properties VALUES ('1','DisplayName','Kari Nordmann'), ('1','PrimaryEmail','kari@x.no'), ('1','PopularityIndex','2')`)
	// CardDAV: the address only in the vCard, folded, with a group prefix
	mkdb(t, filepath.Join(dir, "abook-1.sqlite"), book,
		"INSERT INTO properties VALUES ('a','FirstName','Ola'), ('a','LastName','Hansen'), ('a','_vCard', 'BEGIN:VCARD\r\nFN:Ola H\r\nitem1.EMAIL;PREF=1:ola@y\r\n .no\r\nEMAIL:mailto:ola2@y.no\r\nEND:VCARD')")
	mkdb(t, filepath.Join(dir, "history.sqlite"), book,
		`INSERT INTO properties VALUES ('9','PrimaryEmail','KARI@x.no'), ('9','DisplayName','kari'), ('9','PopularityIndex','5')`)
	mkdb(t, filepath.Join(dir, "global-messages-db.sqlite"),
		`CREATE TABLE contacts (id INTEGER PRIMARY KEY, popularity INTEGER, name TEXT)`,
		`CREATE TABLE identities (id INTEGER PRIMARY KEY, contactID INTEGER, kind TEXT, value TEXT)`,
		`INSERT INTO contacts VALUES (1, 100, 'Spammy'), (2, 3, 'Kari N.')`,
		`INSERT INTO identities VALUES (1, 1, 'email', 'news@shop.no'), (2, 2, 'email', 'kari@x.no'), (3, 2, 'im', 'kari')`)
	cs, err := Load(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Contact{}
	for _, c := range cs {
		got[c.Email] = c
	}
	if len(cs) != 4 {
		t.Fatalf("got %+v", cs)
	}
	if k := got["kari@x.no"]; k.Name != "Kari Nordmann" || k.Score != 2+5+3+bookBonus {
		t.Fatalf("kari %+v", k)
	}
	if o := got["ola@y.no"]; o.Name != "Ola Hansen" || got["ola2@y.no"].Email == "" {
		t.Fatalf("vcard %+v", cs)
	}
	if cs[0].Email != "news@shop.no" {
		t.Fatalf("order %+v", cs)
	}
}

func TestLoadMissingProfile(t *testing.T) {
	if _, err := Load(context.Background(), t.TempDir()); err == nil {
		t.Fatal("empty profile gave no error")
	}
}

func TestMatch(t *testing.T) {
	cs := []Contact{
		{Name: "Bjørn Olsen", Email: "bjorn@x.no", Score: 9},
		{Name: "Kari Nordmann", Email: "kari@jobbi.no", Score: 5},
		{Name: "Anne Kari", Email: "anne@y.no", Score: 1},
	}
	names := func(cs []Contact) (s []string) {
		for _, c := range cs {
			s = append(s, c.Email)
		}
		return s
	}
	if got := names(Match(cs, "ari", 0)); len(got) != 2 || got[0] != "kari@jobbi.no" {
		t.Fatalf("substring %v", got)
	}
	if got := names(Match(cs, "kari", 0)); len(got) != 2 || got[0] != "kari@jobbi.no" || got[1] != "anne@y.no" {
		t.Fatalf("word start %v", got)
	}
	if got := names(Match(cs, "BJØRN x.no", 0)); len(got) != 1 {
		t.Fatalf("all words %v", got)
	}
	if got := Match(cs, "", 2); len(got) != 2 {
		t.Fatalf("limit %v", got)
	}
}

func TestString(t *testing.T) {
	for c, want := range map[Contact]string{
		{Email: "a@x"}:                   "a@x",
		{Name: "a@x", Email: "a@x"}:      "a@x",
		{Name: "Pål Ø", Email: "p@x"}:    "Pål Ø <p@x>",
		{Name: `Doe, "J"`, Email: "j@x"}: `"Doe, \"J\"" <j@x>`,
	} {
		if got := c.String(); got != want {
			t.Errorf("%+v: %q want %q", c, got, want)
		}
	}
}
