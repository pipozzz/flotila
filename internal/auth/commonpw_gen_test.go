package auth

import (
	"bufio"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// How many entries of each kind commonpw.bin holds.
const (
	genFull  = 65000
	genBases = 10000
)

const commonPWHeader = `flotila common password list: 32-bit truncated SHA-256 hashes, Golomb-Rice coded
(internal/auth/commonpw.go). Derived from xato-net-10-million-passwords-1000000.txt
in SecLists, https://github.com/danielmiessler/SecLists
MIT License, Copyright (c) 2018 Daniel Miessler. Permission is hereby granted,
free of charge, to any person obtaining a copy of this software and associated
documentation files, to deal in the Software without restriction, subject to
including the copyright notice and this permission notice in all copies.
THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND.
`

// TestGenCommonPasswords writes commonpw.bin from the list file named by
// FLOTILA_GEN_COMMONPW (most frequent first, one password a line).
func TestGenCommonPasswords(t *testing.T) {
	src := os.Getenv("FLOTILA_GEN_COMMONPW")
	if src == "" {
		t.Skip("FLOTILA_GEN_COMMONPW not set")
	}
	f, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	seen := map[uint32]bool{}
	full, bases := 0, 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		low := strings.ToLower(strings.TrimRight(sc.Text(), "\r"))
		if n := utf8.RuneCountInString(low); full < genFull && n >= MinPassword && n <= MaxMinPassword {
			if h := pwHash(low); !seen[h] {
				seen[h] = true
				full++
			}
		}
		if core, affix := passwordCore(low); bases < genBases && affix <= maxAffix && utf8.RuneCountInString(core) >= 4 && utf8.RuneCountInString(core) <= 20 {
			if h := pwHash("base:" + core); !seen[h] {
				seen[h] = true
				bases++
			}
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	hs := make([]uint32, 0, len(seen))
	for h := range seen {
		hs = append(hs, h)
	}
	slices.Sort(hs)
	out := encodeHashSet(commonPWHeader, hs)
	if err := os.WriteFile("commonpw.bin", out, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d full, %d bases, %d bytes", full, bases, len(out))
}
