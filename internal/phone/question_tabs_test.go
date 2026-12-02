package phone

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/proto"
)

// Claude Code's AskUserQuestion with several questions, as it draws it
// (2.1.334, read off a real pane): a tab a question, a multi-select one
// ticking [✔] with Enter and moving on with an unnumbered Submit row, and
// "Chat about this" numbered on below a rule.
func tabbed(body ...string) []string {
	rule := strings.Repeat("─", 40)
	return append(append([]string{"❯ Use the AskUserQuestion tool exactly once", rule, "←  ☐ Colour  ☐ Fruits  ✔ Submit  →"}, body...),
		"Enter to select · Tab/Arrow keys to navigate · Esc to cancel")
}

var rule = strings.Repeat("─", 40)

func blockedOn(message string) proto.PaneInfo {
	return proto.PaneInfo{ID: "p9", Agent: &proto.AgentStatus{Name: "claude", State: proto.AgentBlocked, Message: message, Since: time.Unix(5, 0)}}
}

func labels(q *Question) []string {
	var out []string
	for _, c := range q.Choices {
		out = append(out, c.Choice+" "+c.Label)
	}
	return out
}

func TestTabbedQuestionSingle(t *testing.T) {
	screen := tabbed("Pick a colour?", "❯ 1. Red", "     The colour red", "  2. Blue", "     The colour blue", "  3. Type something.", rule, "  4. Chat about this")
	// The hook's message names the first question of all of them; the
	// screen says which is asked now.
	q := readQuestion(blockedOn("answer: Pick a colour? · Which fruits?"), screen)
	if q.Text != "Pick a colour?" {
		t.Errorf("text %q", q.Text)
	}
	// "Chat about this", under the rule, is no answer to it.
	if got := labels(q); !slices.Equal(got, []string{"1 Red", "2 Blue", "3 Type something."}) {
		t.Errorf("choices %q", got)
	}
	if k, _ := choiceKeys(screen, "2"); !slices.Equal(k, []string{"down", "enter"}) {
		t.Errorf("keys %v", k)
	}
}

func multi(cursorAt string) []string {
	row := func(at, s string) string {
		if at == cursorAt {
			return "❯ " + s
		}
		return "  " + s
	}
	submit := "     Submit"
	if cursorAt == "s" {
		submit = "❯    Submit"
	}
	return tabbed("Which fruits?",
		row("1", "1. [ ] Apple"), "         Apple",
		row("2", "2. [✔] Pear"), "         Pear",
		row("3", "3. [ ] Plum"), "         Plum",
		row("4", "4. [ ] Type something"), submit, rule,
		row("5", "5. Chat about this"))
}

func TestTabbedQuestionMultiSelect(t *testing.T) {
	q := readQuestion(blockedOn("answer: Pick a colour?"), multi("1"))
	if q.Text != "Which fruits?" {
		t.Errorf("text %q", q.Text)
	}
	// In the cursor's order, with Submit where it is drawn.
	want := []string{"1 [ ] Apple", "2 [✔] Pear", "3 [ ] Plum", "4 [ ] Type something", "s Submit"}
	if got := labels(q); !slices.Equal(got, want) {
		t.Fatalf("choices %q", got)
	}
	for _, c := range []struct {
		at, choice string
		keys       []string
	}{
		{"1", "2", []string{"down", "enter"}},
		{"1", "s", []string{"down", "down", "down", "down", "enter"}},
		// The cursor on Submit, or on the row below the rule: still a
		// menu, and the keys count Submit's row.
		{"s", "2", []string{"up", "up", "up", "enter"}},
		{"s", "s", []string{"enter"}},
		{"5", "s", []string{"up", "enter"}},
		{"5", "1", []string{"up", "up", "up", "up", "up", "enter"}},
	} {
		k, ok := choiceKeys(multi(c.at), c.choice)
		if !ok || !slices.Equal(k, c.keys) {
			t.Errorf("cursor on %s, choice %s: %v %v, want %v", c.at, c.choice, k, ok, c.keys)
		}
	}
	if q := readQuestion(blockedOn(""), multi("s")); q == nil || len(q.Choices) != 5 || !q.Choices[4].Default {
		t.Errorf("cursor on Submit: %+v", q)
	}
	// The cursor under the rule: the same choices, none of them its.
	if q := readQuestion(blockedOn(""), multi("5")); q == nil || len(q.Choices) != 5 || slices.ContainsFunc(q.Choices, func(c Choice) bool { return c.Default }) {
		t.Errorf("cursor on Chat about this: %+v", q)
	}
	if _, ok := choiceKeys(multi("1"), "5"); ok {
		t.Error("the row under the rule chosen")
	}
}

func TestTabbedQuestionReview(t *testing.T) {
	screen := tabbed("Review your answers", " ● Pick a colour?", "   → Red", " ● Which fruits?", "   → Pear", "❯ 1. Submit answers", "  2. Cancel")
	q := readQuestion(blockedOn("answer: Pick a colour?"), screen)
	if !strings.HasPrefix(q.Text, "Review your answers") || !strings.Contains(q.Text, "→ Pear") {
		t.Errorf("text %q", q.Text)
	}
	if got := labels(q); !slices.Equal(got, []string{"1 Submit answers", "2 Cancel"}) {
		t.Errorf("choices %q", got)
	}
}

// A checkbox menu's Submit is only Submit under a checkbox menu: a plain
// "Submit" choice's description, or a line in an answer, is not one.
func TestSubmitOnlyUnderCheckboxes(t *testing.T) {
	screen := []string{"Pick one", "❯ 1. Send it", "     Submit", "  2. Keep it"}
	q := readQuestion(blockedOn("Pick one"), screen)
	if got := labels(q); !slices.Equal(got, []string{"1 Send it", "2 Keep it"}) {
		t.Errorf("choices %q", got)
	}
}
