package tb

import (
	"os"
	"testing"
	"time"
)

func TestRestartable(t *testing.T) {
	old, young := 5*time.Minute, 30*time.Second
	for _, tc := range []struct {
		args []string
		age  time.Duration
		want bool
	}{
		{[]string{"/usr/lib/thunderbird/thunderbird"}, old, true},
		{[]string{"thunderbird", "-mail"}, old, true},
		{[]string{"thunderbird"}, young, false}, // may still be connecting, or another OpenWindow's window
		{[]string{"thunderbird", "--headless"}, old, false},
		{[]string{"thunderbird", "-contentproc", "1"}, old, false},
		{[]string{"thunderbird", "-P", "work"}, old, false}, // another profile: no add-on to answer
		{[]string{"thunderbird", "--profile", "/tmp/p"}, old, false},
		{[]string{"thunderbird", "--ProfileManager"}, old, false},
		{[]string{"lazythunder"}, old, false},
	} {
		if got := restartable(tc.args, tc.age); got != tc.want {
			t.Errorf("restartable(%q, %s) = %v", tc.args, tc.age, got)
		}
	}
}

func TestStartTime(t *testing.T) {
	up, err := uptime()
	if err != nil {
		t.Fatal(err)
	}
	start, err := startTime(os.Getpid())
	if err != nil || start <= 0 || start > up || up-start > time.Minute {
		t.Fatalf("start %s, uptime %s, err %v", start, up, err)
	}
}
