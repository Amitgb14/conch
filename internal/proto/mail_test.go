package proto

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A time not set is left out, not sent as year 1: omitempty does nothing
// for a time.Time, and a client reading "0001-01-01T00:00:00Z" as a date
// would say a held message was delivered two thousand years ago.
func TestMailLeavesUnsetTimesOut(t *testing.T) {
	raw, err := json.Marshal(Mail{ID: "m1", To: "p2", Text: "hi", State: MailHeld, Sent: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, key := range []string{"wait_until", "delivered", "pane_created", "from_created", "0001-01-01"} {
		if strings.Contains(s, key) {
			t.Errorf("%s in %s", key, s)
		}
	}
	if !strings.Contains(s, `"sent":"2026-11-30T10:00:00Z"`) {
		t.Errorf("sent missing: %s", s)
	}
	var back Mail
	if err := json.Unmarshal(raw, &back); err != nil || !back.WaitUntil.IsZero() || back.Open() != true {
		t.Fatalf("%+v %v", back, err)
	}
}
