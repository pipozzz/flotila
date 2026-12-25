package auth

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"sync"
	"unicode"
)

// The common password list (commonpw.bin) holds 32-bit truncated SHA-256
// hashes, never the passwords, sorted and Golomb-Rice coded:
//
//   - the most frequent passwords of 10-64 characters from the xato.net
//     list of the 1,000,000 most common passwords in SecLists
//     (https://github.com/danielmiessler/SecLists,
//     Passwords/Common-Credentials/xato-net-10-million-passwords-1000000.txt,
//     MIT License, Copyright (c) 2018 Daniel Miessler), lowercased;
//   - the base words of the most frequent passwords of any length (letters
//     left after stripping digits and symbols at the ends, leetspeak
//     undone: see passwordCore), hashed with a "base:" prefix.
//
// A random password hits a 32-bit hash with a probability of about 2e-5.
// The file starts with a text header naming the source and the licence,
// ended by a NUL byte; then the count (uint32, big endian), the Rice
// parameter k (one byte) and the coded gaps between the sorted hashes.
// TestGenCommonPasswords (FLOTILA_GEN_COMMONPW=<list file>) writes it.
//
//go:embed commonpw.bin
var commonPWData []byte

var commonPW = sync.OnceValue(func() []uint32 {
	hs, err := decodeHashSet(commonPWData)
	if err != nil {
		panic("auth: commonpw.bin: " + err.Error())
	}
	return hs
})

func pwHash(s string) uint32 {
	h := sha256.Sum256([]byte(s))
	return binary.BigEndian.Uint32(h[:4])
}

func inCommon(s string) bool {
	_, ok := slices.BinarySearch(commonPW(), pwHash(s))
	return ok
}

// leet undoes the usual character substitutions.
var leet = strings.NewReplacer("0", "o", "1", "i", "3", "e", "4", "a", "5", "s", "7", "t", "@", "a", "$", "s", "!", "i")

// passwordCore: the lowercased password without the digits and symbols at
// its ends, leetspeak undone; affix is how many characters were cut.
func passwordCore(pw string) (core string, affix int) {
	low := strings.ToLower(pw)
	trimmed := strings.TrimFunc(low, func(r rune) bool { return !unicode.IsLetter(r) })
	affix = len([]rune(low)) - len([]rune(trimmed))
	return leet.Replace(trimmed), affix
}

// encodeHashSet writes the hashes (sorted, distinct) after header.
func encodeHashSet(header string, hs []uint32) []byte {
	n := len(hs)
	k := uint8(0)
	if n > 0 {
		mean := (uint64(1) << 32) / uint64(n)
		for (uint64(1) << (k + 1)) <= mean*7/10 { // k ≈ log2(mean·ln2)
			k++
		}
	}
	var out bytes.Buffer
	out.WriteString(header)
	out.WriteByte(0)
	var cnt [4]byte
	binary.BigEndian.PutUint32(cnt[:], uint32(n))
	out.Write(cnt[:])
	out.WriteByte(k)
	var cur byte
	nbits := 0
	put := func(bit uint32) {
		cur = cur<<1 | byte(bit&1)
		nbits++
		if nbits == 8 {
			out.WriteByte(cur)
			cur, nbits = 0, 0
		}
	}
	prev := uint32(0)
	for _, h := range hs {
		gap := h - prev
		prev = h
		for q := gap >> k; q > 0; q-- {
			put(1)
		}
		put(0)
		for b := int(k) - 1; b >= 0; b-- {
			put(gap >> uint(b))
		}
	}
	if nbits > 0 {
		out.WriteByte(cur << (8 - nbits))
	}
	return out.Bytes()
}

func decodeHashSet(data []byte) ([]uint32, error) {
	i := bytes.IndexByte(data, 0)
	if i < 0 || len(data) < i+6 {
		return nil, errors.New("no header")
	}
	data = data[i+1:]
	n := binary.BigEndian.Uint32(data)
	k := data[4]
	if k > 31 || int(n) > len(data)*8 {
		return nil, errors.New("bad parameters")
	}
	data = data[5:]
	pos := 0 // bit position
	bit := func() (uint32, bool) {
		if pos >= len(data)*8 {
			return 0, false
		}
		b := data[pos/8] >> (7 - pos%8) & 1
		pos++
		return uint32(b), true
	}
	hs := make([]uint32, 0, n)
	prev := uint32(0)
	for range n {
		q := uint32(0)
		for {
			b, ok := bit()
			if !ok {
				return nil, errors.New("truncated")
			}
			if b == 0 {
				break
			}
			q++
		}
		r := uint32(0)
		for range k {
			b, ok := bit()
			if !ok {
				return nil, errors.New("truncated")
			}
			r = r<<1 | b
		}
		prev += q<<k | r
		hs = append(hs, prev)
	}
	return hs, nil
}
