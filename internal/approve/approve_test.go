package approve

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/bogware/disk-space-cowboy/internal/plan"
)

func TestParseSelection(t *testing.T) {
	got, err := ParseSelection("1-3, 7 5", 9)
	if err != nil || !reflect.DeepEqual(got, []int{1, 2, 3, 5, 7}) {
		t.Fatalf("got %v %v", got, err)
	}
	for _, bad := range []string{"0", "10", "3-1", "x", ""} {
		if _, err := ParseSelection(bad, 9); err == nil {
			t.Errorf("ParseSelection(%q) accepted", bad)
		}
	}
}

func testPlan() *plan.Plan {
	p := plan.New("t", "test")
	p.AddCommand([]string{"echo"}, 1, "a", "x")
	p.AddCommand([]string{"echo"}, 2, "b", "x")
	return p
}

func TestAskDefaultsToDecline(t *testing.T) {
	var out bytes.Buffer
	ids, err := Ask(&out, NewStdinReader(strings.NewReader("\n"), &out), testPlan())
	if err != nil || len(ids) != 0 {
		t.Fatalf("empty answer approved %v (%v)", ids, err)
	}
}

func TestAskAllAndSelect(t *testing.T) {
	var out bytes.Buffer
	ids, _ := Ask(&out, NewStdinReader(strings.NewReader("a\n"), &out), testPlan())
	if !reflect.DeepEqual(ids, []int{1, 2}) {
		t.Fatalf("all = %v", ids)
	}
	ids, _ = Ask(&out, NewStdinReader(strings.NewReader("s\n2\ny\n"), &out), testPlan())
	if !reflect.DeepEqual(ids, []int{2}) {
		t.Fatalf("select = %v", ids)
	}
	ids, _ = Ask(&out, NewStdinReader(strings.NewReader("s\n2\nn\n"), &out), testPlan())
	if len(ids) != 0 {
		t.Fatalf("unconfirmed select = %v", ids)
	}
}

func TestRenderShowsShortenedRowsInFullAndSanitizes(t *testing.T) {
	p := plan.New("evil\x1b[2Jtitle", "agent")
	longWhy := "[review] node_modules — restore with npm install; project in active use"
	p.AddCommand([]string{"echo", strings.Repeat("x", 90)}, 1, longWhy, "x")
	p.AddCommand([]string{"echo"}, 1, "bidi \u202egnp.exe", "x")
	var out bytes.Buffer
	Render(&out, p)
	s := out.String()
	if strings.Contains(s, "\x1b[2J") || strings.Contains(s, "\u202e") {
		t.Fatalf("control or bidi characters reached the terminal:\n%q", s)
	}
	if !strings.Contains(s, "project in active use") || !strings.Contains(s, strings.Repeat("x", 90)) {
		t.Fatalf("shortened row not printed in full:\n%s", s)
	}
	if !strings.Contains(s, "written by the AI") {
		t.Fatal("agent plan not labelled")
	}
}
