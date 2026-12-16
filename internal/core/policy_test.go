package core

import (
	"errors"
	"math"
	"strings"
	"testing"
)

func TestIconRefusals(t *testing.T) {
	big := make([]byte, MaxIconBytes+1)
	heavy := append(pngBytes(8, 8), make([]byte, MaxIconBytes)...) // a valid header, then too many bytes
	if _, err := ValidateIcon(Icon{PNG: heavy}); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("heavy png: %v", err)
	}
	if _, err := ValidateIcon(Icon{PNG: []byte("GIF89a....")}); err == nil || !strings.Contains(err.Error(), "png:") {
		t.Errorf("not a png must say so: %v", err)
	}
	for name, c := range map[string]struct {
		icon Icon
		bad  bool
	}{
		"empty":         {Icon{}, false},
		"symbol":        {Icon{Symbol: "bolt.fill"}, false},
		"png":           {Icon{PNG: pngBytes(16, 16)}, false},
		"png at cap":    {Icon{PNG: pngBytes(MaxIconPixels, MaxIconPixels)}, false},
		"both":          {Icon{PNG: pngBytes(1, 1), Symbol: "x"}, true},
		"symbol space":  {Icon{Symbol: "a b"}, true},
		"symbol long":   {Icon{Symbol: strings.Repeat("a", MaxSymbolBytes+1)}, true},
		"png too heavy": {Icon{PNG: big}, true},
		"not a png":     {Icon{PNG: []byte("GIF89a....")}, true},
		"png too wide":  {Icon{PNG: pngBytes(MaxIconPixels+1, 1)}, true},
		"png too tall":  {Icon{PNG: pngBytes(1, MaxIconPixels+1)}, true},
	} {
		_, err := ValidateIcon(c.icon)
		if c.bad != (err != nil) || (err != nil && !errors.Is(err, ErrInvalid)) {
			t.Errorf("%s: err = %v, want refusal %v", name, err, c.bad)
		}
	}
	if (Icon{}).Empty() != true || (Icon{Symbol: "a"}).Empty() {
		t.Error("Empty is wrong")
	}
}

// A PNG header that claims a huge bitmap must be refused from the header alone:
// the test builds only the signature and IHDR, so a decoder that allocated the
// bitmap would fail differently (or be killed by the memory limit).
func TestHugePNGHeaderRefusedWithoutDecoding(t *testing.T) {
	hdr := append([]byte("\x89PNG\r\n\x1a\n"), 0, 0, 0, 13, 'I', 'H', 'D', 'R',
		0x7f, 0xff, 0xff, 0xff, 0x7f, 0xff, 0xff, 0xff, 8, 0, 0, 0, 0)
	hdr = append(hdr, 0, 0, 0, 0) // crc: wrong, and DecodeConfig does not need it to be right
	if _, err := ValidateIcon(Icon{PNG: hdr}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
}

// TestBombMenuRefused asserts a REFUSAL for a hundred thousand rows, each with
// the largest icon that passes alone. CI runs it under GOMEMLIMIT and ulimit -v,
// so a validator that built anything proportional to the request would die.
func TestBombMenuRefused(t *testing.T) {
	icon := Icon{PNG: pngBytes(8, 8)}
	m := make([]MenuItem, 100_000)
	for i := range m {
		m[i] = MenuItem{ID: "i", Label: "row", Icon: icon}
	}
	if err := ValidateMenu(m); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
	if err := ValidateMenu([]MenuItem{{ID: "a", Label: strings.Repeat("x", 50<<20)}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a 50 MiB label: %v", err)
	}
}

func TestTextAndEar(t *testing.T) {
	ok := EarSpec{Icon: Icon{Symbol: "bolt"}, Text: "82%", Badge: "3"}
	if err := ValidateEar(ok); err != nil {
		t.Fatal(err)
	}
	if ok.Empty() || !(EarSpec{}).Empty() {
		t.Error("Empty is wrong")
	}
	for name, e := range map[string]EarSpec{
		"bad icon":     {Icon: Icon{Symbol: "a b"}},
		"long text":    {Text: strings.Repeat("é", MaxTextRunes+1)},
		"utf8":         {Text: "\xff"},
		"control":      {Text: "a\x1bb"},
		"long badge":   {Badge: "123456789"},
		"control name": {Badge: "\n"},
	} {
		if err := ValidateEar(e); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if ValidateApp("") == nil || ValidateApp(strings.Repeat("a", MaxAppRunes+1)) == nil || ValidateApp("ok") != nil {
		t.Error("app names")
	}
}

func rows(n int, prefix string) []MenuItem {
	var out []MenuItem
	for i := 0; i < n; i++ {
		out = append(out, MenuItem{ID: prefix + string(rune('a'+i)), Label: "row"})
	}
	return out
}

func TestMenuRefusals(t *testing.T) {
	deep := []MenuItem{{ID: "a", Label: "a", Submenu: []MenuItem{{ID: "b", Label: "b", Submenu: rows(1, "z")}}}}
	many := rows(MaxRowsPerLevel, "t")
	for i := range many {
		many[i].Submenu = rows(MaxRowsPerLevel, many[i].ID)
	}
	icons := []MenuItem{}
	// Each icon is under its own cap (trailing bytes are ignored by the header
	// read) but together they exceed the per-request budget.
	padded := append(pngBytes(8, 8), make([]byte, MaxIconBytes-2048)...)
	for i := 0; i < 6; i++ {
		icons = append(icons, MenuItem{ID: string(rune('a' + i)), Label: "x", Icon: Icon{PNG: padded}})
	}
	for name, m := range map[string][]MenuItem{
		"none":          nil,
		"too many rows": rows(MaxRowsPerLevel+1, "r"),
		"too deep":      deep,
		"too many all":  many,
		"dup id":        {{ID: "a", Label: "x"}, {ID: "a", Label: "y"}},
		"no id":         {{Label: "x"}},
		"long id":       {{ID: strings.Repeat("i", MaxIDBytes+1), Label: "x"}},
		"id in bytes":   {{ID: strings.Repeat("é", MaxIDBytes/2+1), Label: "x"}}, // few runes, too many bytes
		"no label":      {{ID: "a"}},
		"bad icon":      {{ID: "a", Label: "x", Icon: Icon{Symbol: "a b"}}},
		"submenu bad":   {{ID: "a", Label: "x", Submenu: []MenuItem{{ID: "b"}}}},
		"submenu rows":  {{ID: "a", Label: "x", Submenu: rows(MaxRowsPerLevel+1, "s")}},
		"icon bytes":    icons,
	} {
		if err := ValidateMenu(m); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	good := []MenuItem{{ID: "a", Label: "x", Submenu: rows(2, "s")}, {ID: "b", Label: "y", Disabled: true}}
	if err := ValidateMenu(good); err != nil {
		t.Fatal(err)
	}
}

func TestNotifyValidation(t *testing.T) {
	half, nan, two := 0.5, math.NaN(), 2.0
	if ms, err := ValidateNotify("hi", "", 0, &half); err != nil || ms != DefaultNotifyMS {
		t.Fatalf("%d %v", ms, err)
	}
	if ms, err := ValidateNotify("hi", "sub", 500, nil); err != nil || ms != 500 {
		t.Fatalf("%d %v", ms, err)
	}
	for name, f := range map[string]func() error{
		"empty":    func() error { _, e := ValidateNotify("", "", 0, nil); return e },
		"sub":      func() error { _, e := ValidateNotify("a", "\x00", 0, nil); return e },
		"duration": func() error { _, e := ValidateNotify("a", "", MaxNotifyMillis+1, nil); return e },
		"nan":      func() error { _, e := ValidateNotify("a", "", 0, &nan); return e },
		"range":    func() error { _, e := ValidateNotify("a", "", 0, &two); return e },
	} {
		if err := f(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func FuzzValidate(f *testing.F) {
	f.Add([]byte("\x89PNG\r\n\x1a\n"), "bolt.fill", "text", "id")
	f.Add(pngBytes(4, 4), "", "a\x00b", "")
	f.Add([]byte{}, "\xff", "", "x")
	f.Fuzz(func(t *testing.T, png []byte, symbol, text, id string) {
		// Nothing a client can send may panic, and an accepted icon respects
		// the caps.
		n, err := ValidateIcon(Icon{PNG: png, Symbol: symbol})
		if err == nil && (n > MaxIconBytes || len(symbol) > MaxSymbolBytes) {
			t.Fatalf("accepted an oversized icon: %d bytes", n)
		}
		_ = ValidateEar(EarSpec{Icon: Icon{PNG: png}, Text: text, Badge: symbol})
		_ = ValidateMenu([]MenuItem{{ID: id, Label: text, Icon: Icon{PNG: png}, Submenu: []MenuItem{{ID: id + "x", Label: symbol}}}})
		_, _ = ValidateNotify(text, symbol, uint32(len(png)), nil)
		_ = ValidateApp(text)
	})
}
