// Package core is the portable half of notchd: the validation of what a client
// sends and the arbitration of what the notch shows. It has no AppKit, no
// network and no protobuf, so every branch of it is testable on any platform.
package core

import (
	"bytes"
	"errors"
	"fmt"
	"image/png"
	"unicode"
	"unicode/utf8"
)

// The limits. They are constants, not options, so that a bomb test can assert
// each of them and a client can rely on them.
const (
	MaxAppRunes       = 64
	MaxTextRunes      = 200 // the same bound notch applies to a label
	MaxBadgeRunes     = 8
	MaxIDBytes        = 64
	MaxSymbolBytes    = 64
	MaxIconBytes      = 64 << 10 // one PNG
	MaxIconPixels     = 128      // width and height, each
	MaxRequestIcons   = 256 << 10
	MaxRowsPerLevel   = 12 // notch.MaxMenuRows
	MaxMenuItems      = 64 // all levels together
	MaxNotifyMillis   = 60_000
	DefaultNotifyMS   = 4_000
	MaxMenuTimeoutSec = 120
	DefaultMenuSec    = 30
	MaxTTLSec         = 300
	DefaultTTLSec     = 30
)

// Errors a caller can tell apart; the server maps them to Connect codes.
var (
	ErrInvalid   = errors.New("invalid argument")
	ErrNotFound  = errors.New("no such session")
	ErrExhausted = errors.New("limit reached")
	ErrRate      = errors.New("rate limit")
	ErrExists    = errors.New("already attached")
)

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Icon is PNG bytes or an SF Symbol name, or nothing.
type Icon struct {
	PNG    []byte
	Symbol string
}

// Empty reports an icon that is neither.
func (i Icon) Empty() bool { return len(i.PNG) == 0 && i.Symbol == "" }

// ValidateIcon checks an icon without decoding its pixels: the byte length is
// capped first, then only the PNG header is read (image/png.DecodeConfig reads
// IHDR and stops), and its pixel dimensions are capped before anything could
// allocate a bitmap. It returns the number of PNG bytes the icon holds.
func ValidateIcon(i Icon) (int, error) {
	if len(i.PNG) > 0 && i.Symbol != "" {
		return 0, invalid("an icon is a png or a symbol, not both")
	}
	if i.Symbol != "" {
		if len(i.Symbol) > MaxSymbolBytes {
			return 0, invalid("symbol name longer than %d bytes", MaxSymbolBytes)
		}
		for _, r := range i.Symbol {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_') {
				return 0, invalid("symbol name has a character outside [A-Za-z0-9._-]")
			}
		}
		return 0, nil
	}
	if len(i.PNG) == 0 {
		return 0, nil
	}
	if len(i.PNG) > MaxIconBytes {
		return 0, invalid("png larger than %d bytes", MaxIconBytes)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(i.PNG))
	if err != nil {
		return 0, invalid("png: %v", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxIconPixels || cfg.Height > MaxIconPixels {
		return 0, invalid("png is %dx%d pixels, at most %dx%d", cfg.Width, cfg.Height, MaxIconPixels, MaxIconPixels)
	}
	return len(i.PNG), nil
}

// checkText bounds a string and refuses control characters, which a label has
// no use for and a terminal log would obey.
func checkText(field, s string, max int, required bool) error {
	if required && s == "" {
		return invalid("%s is empty", field)
	}
	if !utf8.ValidString(s) {
		return invalid("%s is not valid UTF-8", field)
	}
	if utf8.RuneCountInString(s) > max {
		return invalid("%s longer than %d characters", field, max)
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return invalid("%s has a control character", field)
		}
	}
	return nil
}

// ValidateApp checks an application name.
func ValidateApp(app string) error { return checkText("app", app, MaxAppRunes, true) }

// EarSpec is what one ear shows.
type EarSpec struct {
	Icon        Icon
	Text, Badge string
}

// Empty reports a spec that clears the ear.
func (e EarSpec) Empty() bool { return e.Icon.Empty() && e.Text == "" && e.Badge == "" }

// ValidateEar checks an ear.
func ValidateEar(e EarSpec) error {
	if _, err := ValidateIcon(e.Icon); err != nil {
		return err
	}
	if err := checkText("text", e.Text, MaxTextRunes, false); err != nil {
		return err
	}
	return checkText("badge", e.Badge, MaxBadgeRunes, false)
}

// MenuItem is one row of a menu.
type MenuItem struct {
	ID       string
	Label    string
	Icon     Icon
	Submenu  []MenuItem
	Disabled bool
}

// ValidateMenu checks a whole menu: row counts, depth, id uniqueness, text and
// the icon bytes of every row together.
func ValidateMenu(items []MenuItem) error {
	if len(items) == 0 {
		return invalid("a menu needs at least one row")
	}
	total, bytesTotal := 0, 0
	seen := map[string]struct{}{}
	var walk func(level []MenuItem, depth int) error
	walk = func(level []MenuItem, depth int) error {
		if len(level) > MaxRowsPerLevel {
			return invalid("a menu level has at most %d rows", MaxRowsPerLevel)
		}
		for _, it := range level {
			total++
			if total > MaxMenuItems {
				return invalid("a menu has at most %d rows in all", MaxMenuItems)
			}
			if len(it.ID) > MaxIDBytes {
				return invalid("item id longer than %d bytes", MaxIDBytes)
			}
			if err := checkText("item id", it.ID, MaxIDBytes, true); err != nil {
				return err
			}
			if _, dup := seen[it.ID]; dup {
				return invalid("item id %q is used twice", it.ID)
			}
			seen[it.ID] = struct{}{}
			if err := checkText("item label", it.Label, MaxTextRunes, true); err != nil {
				return err
			}
			n, err := ValidateIcon(it.Icon)
			if err != nil {
				return err
			}
			if bytesTotal += n; bytesTotal > MaxRequestIcons {
				return invalid("icons of one request larger than %d bytes", MaxRequestIcons)
			}
			if len(it.Submenu) > 0 {
				if depth >= 1 {
					return invalid("menus nest one level deep")
				}
				if err := walk(it.Submenu, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(items, 0)
}

// ValidateNotify checks a notification and returns the duration in
// milliseconds with its default applied.
func ValidateNotify(text, subtitle string, durationMS uint32, fraction *float64) (uint32, error) {
	if err := checkText("text", text, MaxTextRunes, true); err != nil {
		return 0, err
	}
	if err := checkText("subtitle", subtitle, MaxTextRunes, false); err != nil {
		return 0, err
	}
	if durationMS > MaxNotifyMillis {
		return 0, invalid("duration longer than %d ms", MaxNotifyMillis)
	}
	if durationMS == 0 {
		durationMS = DefaultNotifyMS
	}
	if fraction != nil && !(*fraction >= 0 && *fraction <= 1) { // also false for NaN
		return 0, invalid("progress outside [0, 1]")
	}
	return durationMS, nil
}
