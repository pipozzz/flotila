package main

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
)

// A snapshot encrypted by the job decrypts with the identity keygen wrote,
// is told apart from a plain one, and the key file reads like
// age-keygen's (age -d -i opens it too).
func TestSnapshotEncryptDecrypt(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "key.txt")
	if err := snapshotKeygen(key); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(key); fi.Mode().Perm() != 0o600 {
		t.Errorf("key file mode %v", fi.Mode().Perm())
	}
	if err := snapshotKeygen(key); err == nil {
		t.Error("keygen overwrote an existing key file")
	}
	raw, _ := os.ReadFile(key)
	var pub string
	for _, l := range strings.Split(string(raw), "\n") {
		if p, ok := strings.CutPrefix(l, "# public key: "); ok {
			pub = p
		}
	}
	r, err := age.ParseX25519Recipient(pub)
	if err != nil {
		t.Fatalf("public key %q: %v", pub, err)
	}
	plain := bytes.Repeat([]byte("nomad raft snapshot\x00\x1f\x8b"), 10000)
	var enc bytes.Buffer
	if err := encryptTo(&enc, bytes.NewReader(plain), r); err != nil {
		t.Fatal(err)
	}
	if ok, _ := isEncrypted(bufio.NewReader(bytes.NewReader(enc.Bytes()))); !ok {
		t.Error("encrypted snapshot not detected")
	}
	if ok, _ := isEncrypted(bufio.NewReader(bytes.NewReader(plain))); ok {
		t.Error("plain snapshot taken for an encrypted one")
	}
	if ok, err := isEncrypted(bufio.NewReader(strings.NewReader("x"))); ok || err != nil {
		t.Errorf("short input: %v %v", ok, err)
	}
	ids, err := readIdentities(key)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out.snap")
	if err := writeOutput(out, func(w io.Writer) error { return decryptWith(w, bytes.NewReader(enc.Bytes()), ids...) }); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(out); !bytes.Equal(got, plain) {
		t.Error("decrypted snapshot differs")
	}
	other, _ := age.GenerateX25519Identity()
	if err := decryptWith(io.Discard, bytes.NewReader(enc.Bytes()), other); err == nil {
		t.Error("another identity decrypted the snapshot")
	}
	if err := writeOutput(filepath.Join(dir, "bad.snap"), func(w io.Writer) error {
		return decryptWith(w, bytes.NewReader(enc.Bytes()), other)
	}); err == nil {
		t.Error("a failed decryption reported success")
	}
	if _, err := os.Stat(filepath.Join(dir, "bad.snap")); !os.IsNotExist(err) {
		t.Error("a failed decryption left an output file")
	}
}
