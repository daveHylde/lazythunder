package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/daveHylde/lazythunder/internal/tb"
)

const (
	plainSig = "Dave Hyldgaard\nAcme AS | +47 12 34 56 78"
	htmlSig  = `<b>Dave Hyldgaard</b><br><a href="https://acme.no">Acme AS</a>`
)

// signedAccounts has one identity per kind of signature: plain text, HTML, none.
var signedAccounts = []tb.Account{{ID: "account1", Identities: []tb.Identity{
	{ID: "id1", Email: "plain@x.no", Name: "Dave Hyldgaard", Signature: plainSig},
	{ID: "id2", Email: "html@x.no", Name: "Dave Hyldgaard", Signature: htmlSig, SignatureIsHTML: true},
	{ID: "id3", Email: "none@x.no", Name: "Dave Hyldgaard"},
}}}

func TestReviseDraftSignsOffWithTheIdentitysSignature(t *testing.T) {
	configDir(t, nil)
	for from, want := range map[string]string{
		"plain@x.no": plainSig,
		"html@x.no":  "first name: Dave",
		"none@x.no":  "first name: Dave",
	} {
		srv, reqs := llm(t, func(int) string {
			return choice(`{"content":"{\"subject\":\"\",\"to\":\"\",\"cc\":\"\",\"lines\":[\"Hi\"],\"note\":\"ok\"}"}`)
		})
		a := &Agent{URL: srv.URL, HTTP: srv.Client(), accounts: signedAccounts}
		if _, err := a.ReviseDraft(context.Background(), tb.Draft{Kind: tb.Reply, From: from}, "", nil, "say hi"); err != nil {
			t.Fatal(err)
		}
		sys := reqs()[0]["messages"].([]any)[0].(map[string]any)["content"].(string)
		if !strings.Contains(sys, want) || !strings.Contains(sys, "closing phrase") {
			t.Errorf("%s: system prompt lacks the sign-off %q:\n%s", from, want, sys)
		}
		if strings.Contains(sys, "Acme AS") != (from == "plain@x.no") || strings.Contains(sys, "<b>") {
			t.Errorf("%s: only a plain-text signature goes into the prompt, never HTML:\n%s", from, sys)
		}
	}
}

func TestAskGivesEachIdentitysSignOff(t *testing.T) {
	configDir(t, nil)
	srv, seen := fakeLLM(t, `{"content":"ok"}`)
	a := &Agent{URL: srv.URL, HTTP: srv.Client(), accounts: signedAccounts}
	if _, err := a.Ask(context.Background(), "write to b", "inbox", Hooks{Status: func(string) {}}); err != nil {
		t.Fatal(err)
	}
	sys := (*seen)[0][0].Content
	plain := strings.Index(sys, "<plain@x.no>")
	html := strings.Index(sys, "<html@x.no>")
	none := strings.Index(sys, "<none@x.no>")
	if plain < 0 || html < 0 || none < 0 {
		t.Fatalf("identities missing:\n%s", sys)
	}
	if s := sys[plain:html]; !strings.Contains(s, plainSig) || !strings.Contains(s, "closing phrase") {
		t.Errorf("plain-text identity lacks its signature:\n%s", s)
	}
	for _, s := range []string{sys[html:none], sys[none:strings.Index(sys, "Current view")]} {
		if !strings.Contains(s, "first name: Dave") || strings.Contains(s, "Acme AS") || strings.Contains(s, "<b>") {
			t.Errorf("HTML or empty signature: want the first name, never the HTML:\n%s", s)
		}
	}
}

func TestReviseDraftFromNoIdentitySignsOffWithTheClosingAlone(t *testing.T) {
	configDir(t, nil)
	srv, reqs := llm(t, func(int) string {
		return choice(`{"content":"{\"subject\":\"\",\"to\":\"\",\"cc\":\"\",\"lines\":[\"Hi\"],\"note\":\"ok\"}"}`)
	})
	a := &Agent{URL: srv.URL, HTTP: srv.Client(), accounts: signedAccounts}
	if _, err := a.ReviseDraft(context.Background(), tb.Draft{Kind: tb.Reply, From: "stranger@y.no"}, "", nil, "say hi"); err != nil {
		t.Fatal(err)
	}
	sys := reqs()[0]["messages"].([]any)[0].(map[string]any)["content"].(string)
	if !strings.Contains(sys, "closing phrase") || strings.Contains(sys, "first name:") {
		t.Errorf("no identity, no name: want the closing phrase alone:\n%s", sys)
	}
}
