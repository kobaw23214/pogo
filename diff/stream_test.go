package diff

import (
	"fmt"
	"strings"
	"testing"
)

func numbered(from, to int) []string {
	var out []string
	for i := from; i <= to; i++ {
		out = append(out, fmt.Sprintf("L%d", i))
	}
	return out
}

func text(lines ...[]string) string {
	var all []string
	for _, l := range lines {
		all = append(all, l...)
	}
	return strings.Join(all, "\n") + "\n"
}

func TestStreamingShowsOnlyTheChangesMadeSoFar(t *testing.T) {
	old := text(numbered(1, 100))

	t.Run("a copy so far is no change, however far it has come", func(t *testing.T) {
		pv, ok := Streaming(old, text(numbered(1, 60)), 2, 40)
		if !ok || pv.Added != 0 || pv.Removed != 0 || pv.Body != "" || pv.Reached != 60 || pv.Base != 100 {
			t.Fatalf("got %+v ok=%v", pv, ok)
		}
	})
	t.Run("a replaced line, and the old lines not reached yet are not removed", func(t *testing.T) {
		pv, ok := Streaming(old, text(numbered(1, 49), []string{"X"}, numbered(51, 70)), 2, 40)
		if !ok || pv.Added != 1 || pv.Removed != 1 {
			t.Fatalf("got +%d -%d ok=%v", pv.Added, pv.Removed, ok)
		}
		for _, want := range []string{" 48 L48", " 49 L49", "- 50 L50", "+ 50 X", " 51 L51", " 52 L52"} {
			if !strings.Contains(pv.Body, want) {
				t.Errorf("body lacks %q:\n%s", want, pv.Body)
			}
		}
		if strings.Contains(pv.Body, "L71") || strings.Contains(pv.Body, "L100") {
			t.Errorf("old lines not yet reached are shown:\n%s", pv.Body)
		}
	})
	t.Run("lines being added read as added while the old text has not come back", func(t *testing.T) {
		pv, ok := Streaming(old, text(numbered(1, 49), []string{"X1", "X2"}), 2, 40)
		if !ok || pv.Added != 2 || pv.Removed != 0 {
			t.Fatalf("got +%d -%d ok=%v:\n%s", pv.Added, pv.Removed, ok, pv.Body)
		}
		pv, ok = Streaming(old, text(numbered(1, 49), []string{"X1", "X2"}, numbered(50, 53)), 2, 40)
		if !ok || pv.Added != 2 || pv.Removed != 0 {
			t.Fatalf("after catching up: +%d -%d ok=%v:\n%s", pv.Added, pv.Removed, ok, pv.Body)
		}
	})
	t.Run("lines left out are removed once the text has gone past them", func(t *testing.T) {
		pv, ok := Streaming(old, text(numbered(1, 49), numbered(55, 58)), 2, 40)
		if !ok || pv.Added != 0 || pv.Removed != 5 {
			t.Fatalf("got +%d -%d ok=%v:\n%s", pv.Added, pv.Removed, ok, pv.Body)
		}
	})
	t.Run("many changes keep the newest rows", func(t *testing.T) {
		var typed []string
		for i := 1; i <= 100; i++ {
			if i%10 == 0 {
				typed = append(typed, fmt.Sprintf("changed %d", i))
			} else {
				typed = append(typed, fmt.Sprintf("L%d", i))
			}
		}
		pv, ok := Streaming(old, text(typed), 2, 12)
		// The old L100 is not counted yet: the text has not gone past it, so it
		// may still come (the finished call's own diff counts it).
		if !ok || pv.Added != 10 || pv.Removed != 9 || pv.Earlier == 0 {
			t.Fatalf("got %+v ok=%v", pv, ok)
		}
		if rows := strings.Split(pv.Body, "\n"); len(rows) != 12 || !strings.Contains(pv.Body, "+100 changed 100") {
			t.Fatalf("rows %d, body:\n%s", len(rows), pv.Body)
		}
	})
	t.Run("a text nothing like the old one gives up rather than search", func(t *testing.T) {
		var garbage []string
		for i := 0; i < 700; i++ {
			garbage = append(garbage, fmt.Sprintf("Let me think %d", i))
		}
		if _, ok := Streaming(text(numbered(1, 1000)), text(garbage), 2, 40); ok {
			t.Fatal("a 700-line rewrite was searched")
		}
	})
	t.Run("the old file's own text is not changed by the comparison", func(t *testing.T) {
		lines := numbered(1, 100)
		before := strings.Join(lines, ",")
		Streaming(text(lines), text(numbered(1, 30), []string{"A"}, numbered(31, 40)), 2, 40)
		if strings.Join(lines, ",") != before {
			t.Fatal("Streaming wrote into the caller's lines")
		}
	})
}

func TestBoundedMyersAgreesWithMyers(t *testing.T) {
	a := numbered(1, 80)
	b := append(append(append([]string{}, numbered(1, 20)...), "x", "y"), numbered(25, 80)...)
	want := myers(a, b)
	got, ok := myersBounded(a, b, 100)
	if !ok || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("bounded %v ok=%v, want %v", got, ok, want)
	}
	if _, ok := myersBounded(a, b, 3); ok {
		t.Fatal("a bound below the edit distance still answered")
	}
}
