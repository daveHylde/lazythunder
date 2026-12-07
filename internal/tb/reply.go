package tb

import (
	"mime"
	"net/mail"
	"strings"

	"github.com/daveHylde/lazythunder/internal/contacts"
)

// ReplyRecipients works out the To and Cc of a reply (all: reply all) to a
// message with headers h, the way Thunderbird does, so they can be edited:
// the reply goes to Mail-Reply-To, Reply-To or From; reply all adds To and
// Cc, or follows Mail-Followup-To. own (the user's addresses) are left out,
// unless the message is one's own: then it goes to its recipients again.
func ReplyRecipients(h mail.Header, all bool, own []string) (to, cc string) {
	mine := map[string]bool{}
	for _, a := range own {
		mine[strings.ToLower(strings.TrimSpace(a))] = true
	}
	seen := map[string]bool{}
	pick := func(list ...string) []string {
		var out []string
		for _, f := range list {
			for _, a := range addresses(h, f) {
				k := strings.ToLower(a.Address)
				if k == "" || mine[k] || seen[k] {
					continue
				}
				seen[k] = true
				out = append(out, contacts.Contact{Name: a.Name, Email: a.Address}.String())
			}
		}
		return out
	}
	sender := "From"
	for _, f := range []string{"Mail-Reply-To", "Reply-To"} {
		if h.Get(f) != "" {
			sender = f
			break
		}
	}
	var t, c []string
	switch {
	case all && h.Get("Mail-Followup-To") != "":
		t = pick("Mail-Followup-To")
	case all:
		t, c = pick(sender, "To"), pick("Cc")
	default:
		if t = pick(sender); len(t) == 0 && len(addresses(h, sender)) > 0 { // one's own message: to its recipients again
			t = pick("To")
		}
	}
	if len(t) == 0 {
		t, c = c, nil
	}
	return strings.Join(t, ", "), strings.Join(c, ", ")
}

// addresses parses header field f, decoding encoded names; an unparsable
// field yields its bare addresses where it has any.
func addresses(h mail.Header, f string) []*mail.Address {
	if l, err := h.AddressList(f); err == nil {
		return l
	}
	v, err := new(mime.WordDecoder).DecodeHeader(h.Get(f))
	if err != nil {
		v = h.Get(f)
	}
	var out []*mail.Address
	for _, p := range strings.Split(v, ",") {
		if a, err := mail.ParseAddress(strings.TrimSpace(p)); err == nil {
			out = append(out, a)
		}
	}
	return out
}
