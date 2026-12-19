package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Binary property lists of a few dozen bytes whose lengths lie. A decoder that
// trusts them panics or faults, which would stop every launch of the daemon
// (the link is examined at start).
var (
	// The top object is a UTF-16 string of 2^63 characters.
	bplistHugeUTF16 = []byte("bplist00" +
		"\x6f\x13\x80\x00\x00\x00\x00\x00\x00\x00" + // object 0, at 8
		"\x08" + // offset table, at 18
		"\x00\x00\x00\x00\x00\x00\x01\x01" +
		"\x00\x00\x00\x00\x00\x00\x00\x01" +
		"\x00\x00\x00\x00\x00\x00\x00\x00" +
		"\x00\x00\x00\x00\x00\x00\x00\x12")
	// The top object is a dictionary whose key is an ASCII string of 2^64-8
	// characters.
	bplistHugeKey = []byte("bplist00" +
		"\xd1\x01\x02" + // object 0, at 8
		"\x5f\x13\xff\xff\xff\xff\xff\xff\xff\xf8" + // object 1, at 11
		"\x50" + // object 2, at 21
		"\x08\x0b\x15" + // offset table, at 22
		"\x00\x00\x00\x00\x00\x00\x01\x01" +
		"\x00\x00\x00\x00\x00\x00\x00\x03" +
		"\x00\x00\x00\x00\x00\x00\x00\x00" +
		"\x00\x00\x00\x00\x00\x00\x00\x16")
)

// bundleWithInfo is a bundle folder holding only the given Info.plist.
func bundleWithInfo(t *testing.T, name string, info []byte) string {
	t.Helper()
	bundle := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(filepath.Join(bundle, "Contents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "Contents", "Info.plist"), info, 0o644); err != nil {
		t.Fatal(err)
	}
	return bundle
}

func TestBundleIdentifierReadsTheTopLevelString(t *testing.T) {
	const ours = "<key>CFBundleIdentifier</key><string>" + Identifier + "</string>"
	for name, c := range map[string]struct{ info, want string }{
		"alone":                     {"<plist><dict>" + ours + "</dict></plist>", Identifier},
		"after other values":        {"<plist><dict><key>a</key><true/><key>b</key><array><string>x</string></array>" + ours + "</dict></plist>", Identifier},
		"with a comment and spaces": {"<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!DOCTYPE plist>\n<plist>\n <!-- c -->\n <dict>\n  " + ours + "\n </dict>\n</plist>", Identifier},
		"escaped":                   {"<plist><dict><key>CFBundleIdentifier</key><string>a&amp;b</string></dict></plist>", "a&b"},
		"another top-level one":     {"<plist><dict><key>n</key><dict>" + ours + "</dict><key>CFBundleIdentifier</key><string>other</string></dict></plist>", "other"},

		"only nested":              {"<plist><dict><key>n</key><dict>" + ours + "</dict></dict></plist>", ""},
		"only as a value":          {"<plist><dict><key>n</key><string>CFBundleIdentifier</string><string>" + Identifier + "</string></dict></plist>", ""},
		"not a string":             {"<plist><dict><key>CFBundleIdentifier</key><array><string>" + Identifier + "</string></array></dict></plist>", ""},
		"no value":                 {"<plist><dict><key>CFBundleIdentifier</key></dict></plist>", ""},
		"cut inside the value":     {"<plist><dict><key>CFBundleIdentifier</key><string>" + Identifier, ""},
		"cut inside another value": {"<plist><dict><key>a</key><array>", ""},
		"cut inside a key":         {"<plist><dict><key>CFBundleId", ""},
		"cut after a key":          {"<plist><dict><key>CFBundleIdentifier</key>", ""},
		"array at the top":         {"<plist><array>" + ours + "</array></plist>", ""},
		"not a plist element":      {"<html><dict>" + ours + "</dict></html>", ""},
		"empty plist":              {"<plist></plist>", ""},
		"empty dict":               {"<plist><dict></dict></plist>", ""},
		"empty file":               {"", ""},
		"text":                     {"hello", ""},
		"binary, huge UTF-16":      {string(bplistHugeUTF16), ""},
		"binary, huge key":         {string(bplistHugeKey), ""},
	} {
		t.Run(name, func(t *testing.T) {
			bundle := bundleWithInfo(t, "X.app", []byte(c.info))
			got, err := bundleIdentifier(bundle)
			if got != c.want || (err == nil) != (c.want != "") {
				t.Fatalf("identifier = %q, %v; want %q", got, err, c.want)
			}
			if err != nil && !strings.Contains(err.Error(), bundle) {
				t.Errorf("err = %v; want the file named", err)
			}
		})
	}
}

// The size cap on the file bounds the memory too: no input within it is
// amplified by orders of magnitude.
func TestBundleIdentifierMemoryIsBounded(t *testing.T) {
	const limit = 64 << 20
	fill := func(s string) []byte { return bytes.Repeat([]byte(s), (maxInfoPlist-64)/len(s)) }
	for name, info := range map[string][]byte{
		"nested elements": append([]byte("<plist><dict><key>k</key>"), fill("<a>")...),
		"nested in a key": append([]byte("<plist><dict><key>"), fill("<a>")...),
		"many keys":       append([]byte("<plist><dict>"), fill("<key>k</key><a/>")...),
		"many entities":   append([]byte("<plist><dict><key>"), fill("&lt;")...),
		"many attributes": append([]byte("<plist><dict "), fill("a='' ")...),
	} {
		t.Run(name, func(t *testing.T) {
			bundle := bundleWithInfo(t, "X.app", info)
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			_, err := bundleIdentifier(bundle)
			runtime.ReadMemStats(&after)
			if err == nil {
				t.Error("no refusal")
			}
			if used := after.TotalAlloc - before.TotalAlloc; used > limit {
				t.Errorf("allocated %d bytes for %d bytes of input; limit %d", used, len(info), limit)
			}
		})
	}
}

// FuzzReadIdentifier: no input panics, and what is read comes from the input.
func FuzzReadIdentifier(f *testing.F) {
	f.Add([]byte("<plist><dict><key>CFBundleIdentifier</key><string>" + Identifier + "</string></dict></plist>"))
	f.Add(bplistHugeUTF16)
	f.Add(bplistHugeKey)
	f.Fuzz(func(t *testing.T, data []byte) {
		id, err := readIdentifier(bytes.NewReader(data))
		if err != nil && id != "" {
			t.Errorf("identifier %q beside error %v", id, err)
		}
		if len(id) > len(data) {
			t.Errorf("identifier of %d bytes from %d bytes of input", len(id), len(data))
		}
	})
}
