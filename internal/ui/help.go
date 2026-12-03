package ui

// The ? help screen: key tables grouped by section, laid out in as many
// columns as the terminal fits, scrolling when it is still too tall.

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type helpSection struct {
	title string
	rows  [][2]string // keys, what they do
}

var helpSections = []helpSection{
	{"Tabs", [][2]string{
		{"alt+1", "all inboxes"},
		{"alt+2..9", "one account"},
		{"[  ]", "previous / next tab"},
		{": alt+0", "the Assistant"},
	}},
	{"Navigation", [][2]string{
		{"tab 1 2", "switch between list and message"},
		{"enter", "read the message (resting 1s on it marks it read)"},
		{"h", "back to the list"},
		{"j k", "move"},
		{"g G", "first / last"},
		{"ctrl+d ctrl+u", "scroll half a page"},
		{"space", "page the email"},
		{"pgup pgdown", "always scroll the email"},
		{"n p", "next / previous unread"},
		{"u", "unread only"},
		{"l", "folder picker"},
		{"v", "sidebar (to do, links, attachments)"},
		{"/", "search sender + subject (all time) and text (90 days)"},
		{"F5", "refresh"},
		{"T", "open the Thunderbird window (replaces the headless one, restarts a hung one)"},
	}},
	{"Message", [][2]string{
		{"r R", "reply / reply all"},
		{"f", "forward"},
		{"c", "compose new"},
		{"a", "archive"},
		{"d Del", "delete (to trash)"},
		{"M", "move to folder"},
		{"m", "read / unread"},
		{"S", "star (flag)"},
		{"C", "mark everything in the folder(s) read"},
		{"space", "select; m S a d M then act on all (esc clears)"},
		{"i", "images full screen"},
		{"o", "safe links: n opens [n], enter opens, y copies"},
		{"t", "thread: n opens message n, enter opens"},
		{"y", "copy the login code / booking ref (y+n when several)"},
		{"U", "unsubscribe without a browser, then trash"},
		{"A", "attachments: enter preview, d download, o open"},
	}},
	{"List marks", [][2]string{
		{"● ★", "unread · starred"},
		{"↩ →", "you replied · you forwarded"},
		{"▌", "selected"},
		{"!", "high priority"},
		{"tags", "reply · act · news · rcpt (receipt) · note (notification) · spam"},
	}},
	{"Assistant", [][2]string{
		{": alt+0", "open: ask, search, act (y/n first)"},
		{"z", "summarize the message / thread"},
		{"enter", "ask"},
		{"tab", "Found list: j k move, enter opens, esc back"},
		{"ctrl+n", "new conversation"},
		{"pgup pgdown", "scroll"},
		{"esc", "cancel a running request, else back to mail"},
	}},
	{"Compose (r R f c)", [][2]string{
		{"enter", "write the draft from the gist, then revise it"},
		{"alt+enter", "new line (also ctrl+j)"},
		{"ctrl+z", "undo (AI off: u)"},
		{"ctrl+e", "edit in $EDITOR (AI off: e)"},
		{"pgup pgdown", "scroll the draft"},
		{"alt+up alt+down", "scroll the original (reply, forward)"},
		{"ctrl+s", "send"},
		{"ctrl+d", "save to Drafts"},
		{"esc", "close"},
	}},
	{"Accounts (ctrl+a)", [][2]string{
		{"a", "add an account"},
		{"e", "edit servers / identity"},
		{"D", "remove (local copy only)"},
		{"i", "add an identity"},
		{"x", "delete the identity"},
		{"*", "make the identity default"},
		{"esc", "close"},
	}},
}

const (
	helpColW = 52 // one section column
	helpGap  = 4  // between columns
)

var (
	helpTitle = lipgloss.NewStyle().Bold(true).Foreground(accent)
	helpKey   = lipgloss.NewStyle().Bold(true)
)

// render lays the section out w wide: keys in a column as wide as the
// widest in any section, descriptions wrapped beside them.
func (s helpSection) render(w int) []string {
	kw := 0
	for _, x := range helpSections {
		for _, r := range x.rows {
			kw = max(kw, ansi.StringWidth(r[0]))
		}
	}
	dw := max(10, w-kw-2)
	lines := []string{helpTitle.Render(s.title)}
	for _, r := range s.rows {
		for i, d := range strings.Split(lipgloss.NewStyle().Width(dw).Render(r[1]), "\n") {
			k := ""
			if i == 0 {
				k = r[0]
			}
			lines = append(lines, helpKey.Render(k+strings.Repeat(" ", kw-ansi.StringWidth(k)))+"  "+strings.TrimRight(d, " "))
		}
	}
	return lines
}

// helpBody is the help's sections in columns that fit w, top-aligned and
// balanced by height in reading order.
func helpBody(w int) []string {
	n := max(1, min(len(helpSections), (w+helpGap)/(helpColW+helpGap)))
	colW := min(helpColW, w)
	var blocks [][]string
	total := 0
	for _, s := range helpSections {
		b := append(s.render(colW), "")
		blocks, total = append(blocks, b), total+len(b)
	}
	target := (total + n - 1) / n
	cols := make([][]string, 1, n)
	for _, b := range blocks {
		c := &cols[len(cols)-1]
		if len(*c) > 0 && len(*c)+len(b) > target && len(cols) < n {
			cols = append(cols, nil)
			c = &cols[len(cols)-1]
		}
		*c = append(*c, b...)
	}
	parts := make([]string, 0, 2*len(cols))
	for i, c := range cols {
		if i > 0 {
			parts = append(parts, strings.Repeat(" ", helpGap))
		}
		parts = append(parts, lipgloss.NewStyle().Width(colW).Render(strings.Join(c, "\n")))
	}
	return strings.Split(strings.TrimRight(lipgloss.JoinHorizontal(lipgloss.Top, parts...), "\n "), "\n")
}

// helpRows is how many body rows the help shows at once, and the most it scrolls.
func (m Model) helpRows() (rows, maxTop int) {
	rows = max(1, m.h-6) // border, title + blank, blank + footer
	return rows, max(0, len(helpBody(m.w-6))-rows)
}

func (m Model) viewHelp() string {
	body := helpBody(m.w - 6) // border and padding
	rows, maxTop := m.helpRows()
	top := min(m.helpTop, maxTop)
	body = body[top:min(len(body), top+rows)]
	footer := "any key closes this help"
	if maxTop > 0 {
		footer = "j k scroll · any other key closes this help"
	}
	content := helpTitle.Render("lazythunder — keys") + "\n\n" + strings.Join(body, "\n") + "\n\n" + dim.Render(footer)
	box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(accent).Padding(0, 2).Render(content)
	return lipgloss.Place(m.w, m.h, lipgloss.Center, lipgloss.Center, box)
}

// keyHelp scrolls a help taller than the screen; any other key closes it.
func (m Model) keyHelp(s string) Model {
	_, maxTop := m.helpRows()
	switch {
	case maxTop > 0 && (s == "j" || s == "down"):
		m.helpTop = min(m.helpTop+1, maxTop)
	case maxTop > 0 && (s == "k" || s == "up"):
		m.helpTop = max(m.helpTop-1, 0)
	case maxTop > 0 && (s == "ctrl+d" || s == "pgdown" || s == " "):
		m.helpTop = min(m.helpTop+10, maxTop)
	case maxTop > 0 && (s == "ctrl+u" || s == "pgup"):
		m.helpTop = max(m.helpTop-10, 0)
	default:
		m.mode, m.helpTop = mNormal, 0
	}
	return m
}
