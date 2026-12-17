package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestWrapIndex(t *testing.T) {
	for _, tc := range []struct {
		cur, delta, total, want int
	}{
		{0, 1, 0, 0},
		{0, -1, -3, 0},
		{0, -1, 4, 3},
		{3, 1, 4, 0},
		{1, -6, 4, 3},
		{-1, 0, 5, 4},
		{5, 0, 5, 0},
	} {
		if got := wrapIndex(tc.cur, tc.delta, tc.total); got != tc.want {
			t.Errorf("wrapIndex(%d, %d, %d) = %d, want %d", tc.cur, tc.delta, tc.total, got, tc.want)
		}
	}
}

func TestClampScrollWindow(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		sel, off, total, win int
		wantSel, wantOff     int
	}{
		{"empty", 3, 2, 0, 5, 0, 0},
		{"zero window", 5, 2, 4, 0, 3, 0},
		{"fits window", 2, 1, 3, 6, 2, 0},
		{"scroll down", 5, 0, 10, 4, 5, 2},
		{"scroll up", 1, 4, 10, 4, 1, 1},
		{"clamp high offset", 9, 9, 10, 4, 9, 6},
		{"negative selection", -2, 3, 10, 4, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotSel, gotOff := clampScrollWindow(tc.sel, tc.off, tc.total, tc.win)
			if gotSel != tc.wantSel || gotOff != tc.wantOff {
				t.Fatalf("clampScrollWindow(%d,%d,%d,%d) = (%d,%d), want (%d,%d)",
					tc.sel, tc.off, tc.total, tc.win, gotSel, gotOff, tc.wantSel, tc.wantOff)
			}
		})
	}
}

func TestKeyPredicatesRejectForgedTextAndMods(t *testing.T) {
	if !isPlainEsc(tea.Key{Code: tea.KeyEsc}) {
		t.Fatal("plain Esc should match")
	}
	if isPlainEsc(tea.Key{Code: tea.KeyEsc, Mod: tea.ModAlt}) || isPlainEsc(tea.Key{Code: tea.KeyEsc, Text: "esc"}) {
		t.Fatal("modified or text-bearing Esc must not match")
	}
	if !isPickerPrevKey(tea.Key{Code: tea.KeyUp}) || !isPickerPrevKey(tea.Key{Code: 'p', Mod: tea.ModCtrl}) {
		t.Fatal("Up and Ctrl+P should match isPickerPrevKey")
	}
	if isPickerPrevKey(tea.Key{Code: tea.KeyUp, Mod: tea.ModShift}) || isPickerPrevKey(tea.Key{Code: 'p', Text: "p"}) {
		t.Fatal("Shift+Up or plain p must not match isPickerPrevKey")
	}
	if !isPickerNextKey(tea.Key{Code: tea.KeyDown}) || !isPickerNextKey(tea.Key{Code: 'n', Mod: tea.ModCtrl}) {
		t.Fatal("Down and Ctrl+N should match isPickerNextKey")
	}
	if isPickerNextKey(tea.Key{Code: tea.KeyDown, Text: "down"}) || isPickerNextKey(tea.Key{Code: 'n', Mod: tea.ModAlt}) {
		t.Fatal("text-bearing Down or Alt+N must not match isPickerNextKey")
	}
}
