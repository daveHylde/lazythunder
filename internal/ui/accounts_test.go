package ui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/daveHylde/lazythunder/internal/agent"
	"github.com/daveHylde/lazythunder/internal/tb"
)

func TestParseServers(t *testing.T) {
	ok := map[string]string{"intype": "IMAP", "inhost": "imap.x.org", "inport": "993", "insecurity": "tls",
		"inauth": "password-cleartext", "inuser": "a@x.org",
		"outhost": "smtp.x.org", "outport": "587", "outsecurity": "starttls", "outauth": "oauth2", "outuser": "a@x.org"}
	in, out, err := parseServers(ok, true)
	if err != nil {
		t.Fatal(err)
	}
	if in != (tb.Server{Type: "imap", Hostname: "imap.x.org", Port: 993, SocketType: "tls", Auth: "password-cleartext", Username: "a@x.org"}) ||
		out != (tb.Server{Type: "smtp", Hostname: "smtp.x.org", Port: 587, SocketType: "starttls", Auth: "oauth2", Username: "a@x.org"}) {
		t.Fatalf("got %+v %+v", in, out)
	}
	for k, bad := range map[string]string{"intype": "exchange", "inhost": "", "inport": "70000", "outport": "0",
		"insecurity": "ssl", "outauth": "password", "inuser": ""} {
		v := map[string]string{}
		for kk, vv := range ok {
			v[kk] = vv
		}
		v[k] = bad
		if _, _, err := parseServers(v, true); err == nil {
			t.Errorf("%s=%q accepted", k, bad)
		}
	}
	// editing: no type field (unchanged), outgoing skipped when the account has none
	edit := map[string]string{"inhost": "h.x.org", "inport": "143", "insecurity": "starttls", "inauth": "none", "inuser": ""}
	if in, _, err := parseServers(edit, false); err != nil || in.Type != "" || in.Port != 143 {
		t.Fatalf("edit: %+v %v", in, err)
	}
}

func TestParseNewAccountAndIdentity(t *testing.T) {
	if _, err := parseNewAccount(map[string]string{"name": "A", "email": "a@x.org"}); err != nil {
		t.Fatal(err)
	}
	for _, v := range []map[string]string{{"email": "a@x.org"}, {"name": "A", "email": "a.x.org"}, {"name": "A", "email": "a@x"}} {
		if _, err := parseNewAccount(v); err == nil {
			t.Errorf("%v accepted", v)
		}
	}
	base := tb.IdentityFull{ID: "id2", SignatureIsHTML: true}
	id, err := parseIdentity(map[string]string{"email": "b@x.org", "name": "B", "signature": "-- B"}, base)
	if err != nil || id.ID != "id2" || !id.SignatureIsHTML || id.Signature != "-- B" {
		t.Fatalf("got %+v %v", id, err)
	}
	if _, err := parseIdentity(map[string]string{"email": "b@x.org", "replyTo": "nope"}, base); err == nil {
		t.Error("bad reply-to accepted")
	}
}

func TestPasswordNotTrimmedNorShown(t *testing.T) {
	f := &acctForm{fields: []formField{field("email", "email", " a@x.org ", ""), secretField("password", "password", "")}}
	f.fields[1].in.SetValue(" s3cret ")
	v := f.values()
	if v["email"] != "a@x.org" || v["password"] != " s3cret " {
		t.Fatalf("got %q", v)
	}
	f.focus(1)
	if strings.Contains(f.fields[1].in.View(), "s3cret") {
		t.Fatal("password shown")
	}
}

func TestViewGoneAfterAccountRemoval(t *testing.T) {
	m := Model{folders: []tb.Folder{{ID: "account1://INBOX"}}, view: listView{folderIDs: []string{"account1://INBOX"}}}
	if m.viewGone() {
		t.Fatal("existing folder reported gone")
	}
	m.view.folderIDs = append(m.view.folderIDs, "account9://INBOX")
	if !m.viewGone() {
		t.Fatal("removed account's folder not reported gone")
	}
	if (Model{}).viewGone() {
		t.Fatal("search results (no folders) reported gone")
	}
}

func TestChangedFieldsSendsOnlyEdits(t *testing.T) {
	orig := tb.Server{Type: "imap", Hostname: "imap.x", Port: 993, SocketType: "starttls-optional", Auth: "secure", Username: "me"}
	edited := orig
	edited.Port = 143
	if got := changedFields(orig, edited); got != (tb.Server{Port: 143}) {
		t.Fatalf("got %+v, want only the port", got)
	}
	if got := changedFields(orig, orig); got != (tb.Server{}) {
		t.Fatalf("unchanged server sends %+v", got)
	}
}

func TestStaleAccountResultsKeepTheNewForm(t *testing.T) {
	old, cur := &acctForm{kind: "add"}, &acctForm{kind: "identity"}
	m := Model{accts: &acctScreen{form: cur, busy: true}}
	mm, _, _ := m.acctUpdate(acctConfigMsg{form: old, err: errors.New("x")})
	m = mm.(Model)
	if m.accts.busy || m.accts.form != cur {
		t.Fatalf("stale lookup: busy %v, form replaced %v", m.accts.busy, m.accts.form != cur)
	}
	m.accts.busy = true
	mm, _, _ = m.acctUpdate(acctDoneMsg{form: old, text: "saved"})
	m = mm.(Model)
	if m.accts.busy || m.accts.form != cur {
		t.Fatalf("stale done: busy %v, form closed %v", m.accts.busy, m.accts.form != cur)
	}
	mm, _, _ = m.acctUpdate(acctDoneMsg{form: cur, text: "saved"})
	if mm.(Model).accts.form != nil {
		t.Fatal("own result did not close the form")
	}
}

func TestIdentityFormStyleChoices(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	d := tb.AccountDetails{ID: "account1"}
	f := identityForm(d, tb.IdentityFull{Email: "a@x.org"})
	if v := f.values(); v["tone"] != "friendly" || v["length"] != "medium" {
		t.Fatalf("unconfigured identity shows %q", v)
	}
	if err := agent.SaveStyle("", "a@x.org", agent.Style{Tone: "formal", Length: "long"}); err != nil {
		t.Fatal(err)
	}
	f = identityForm(d, tb.IdentityFull{Email: "a@x.org"})
	if v := f.values(); v["tone"] != "formal" || v["length"] != "long" {
		t.Fatalf("saved style shows %q", v)
	}
	m := Model{accts: &acctScreen{form: f}}
	f.focus(6)
	for range 2 { // long -> short -> medium
		m.keyAcctForm(tea.KeyMsg{Type: tea.KeyRight})
	}
	if got := f.values()["length"]; got != "medium" {
		t.Fatalf("after 2 rights: %q", got)
	}
	m.keyAcctForm(tea.KeyMsg{Type: tea.KeyLeft})
	m.keyAcctForm(tea.KeyMsg{Type: tea.KeySpace}) // short -> medium
	if got := f.values()["length"]; got != "medium" {
		t.Fatalf("after left, space: %q", got)
	}
	if _, err := parseIdentity(f.values(), tb.IdentityFull{}); err != nil {
		t.Fatal(err)
	}
}

func TestIdentityEmailChangeMovesItsStyle(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := agent.SaveStyle("", "old@x.org", agent.Style{Tone: "formal", Length: "long"}); err != nil {
		t.Fatal(err)
	}
	c, _ := newTestHub(t)
	m := testModel(t, c)
	f := identityForm(tb.AccountDetails{ID: "account1"}, tb.IdentityFull{ID: "id1", Email: "old@x.org"})
	f.fields[0].in.SetValue("new@x.org")
	m.accts = &acctScreen{form: f}
	mm, cmd := m.submitAcctForm()
	if done, _ := run(t, cmd).(acctDoneMsg); done.err != nil || mm == nil {
		t.Fatalf("save: %v", done.err)
	}
	if got := agent.StyleFor("new@x.org"); got != (agent.Style{Tone: "formal", Length: "long"}) {
		t.Errorf("the style did not follow the new email: %+v", got)
	}
	if got := agent.StyleFor("old@x.org"); got != agent.DefaultStyle {
		t.Errorf("the old email keeps a style: %+v", got)
	}
}
