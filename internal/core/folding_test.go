package core

import (
	"errors"
	"reflect"
	"testing"
)

func TestEarsFoldAndToggle(t *testing.T) {
	var saved []bool
	r := newRig(t, Config{OnFold: func(f bool) { saved = append(saved, f) }})
	if r.a.EarsFolded() {
		t.Fatal("ears start folded")
	}
	steps := []struct {
		do   func() (bool, error)
		want bool
	}{
		{func() (bool, error) { return r.a.SetEarsFolded(false) }, false}, // unchanged: nothing sent
		{func() (bool, error) { return r.a.SetEarsFolded(true) }, true},
		{func() (bool, error) { return r.a.SetEarsFolded(true) }, true}, // unchanged: nothing sent
		{r.a.ToggleEars, false},
		{r.a.ToggleEars, true},
	}
	for i, s := range steps {
		got, err := s.do()
		if err != nil || got != s.want || r.a.EarsFolded() != s.want {
			t.Fatalf("step %d: %v, %v; want %v", i, got, err, s.want)
		}
	}
	want := []bool{true, false, true}
	if !reflect.DeepEqual(r.d.folds, want) {
		t.Fatalf("display saw %v, want %v", r.d.folds, want)
	}
	if !reflect.DeepEqual(saved, want) {
		t.Fatalf("OnFold saw %v, want %v", saved, want)
	}
}

func TestEarsStartFolded(t *testing.T) {
	var saved []bool
	r := newRig(t, Config{EarsFolded: true, OnFold: func(f bool) { saved = append(saved, f) }})
	if !r.a.EarsFolded() {
		t.Fatal("ears not folded at start")
	}
	if !reflect.DeepEqual(r.d.folds, []bool{true}) {
		t.Fatalf("display saw %v", r.d.folds)
	}
	if len(saved) != 0 {
		t.Fatalf("applying the saved state saved it again: %v", saved)
	}
	if got, err := r.a.SetEarsFolded(true); err != nil || !got || len(r.d.folds) != 1 {
		t.Fatalf("folding folded ears: %v, %v, %v", got, err, r.d.folds)
	}
}

func TestEarsStartFoldedLogsADisplayError(t *testing.T) {
	d := &recorder{foldErr: errors.New("no screen")}
	var log []string
	a := New(d, Config{EarsFolded: true, Log: func(f string, _ ...any) { log = append(log, f) }})
	if !a.EarsFolded() || len(log) != 1 {
		t.Fatalf("folded %v, log %v", a.EarsFolded(), log)
	}
}

func TestEarsDisplayErrorKeepsTheState(t *testing.T) {
	var saved []bool
	r := newRig(t, Config{OnFold: func(f bool) { saved = append(saved, f) }})
	r.d.foldErr = errors.New("no screen")
	got, err := r.a.SetEarsFolded(true)
	if err == nil || !got || !r.a.EarsFolded() {
		t.Fatalf("got %v, %v; folded %v", got, err, r.a.EarsFolded())
	}
	if !reflect.DeepEqual(saved, []bool{true}) {
		t.Fatalf("the request was not saved: %v", saved)
	}
}
