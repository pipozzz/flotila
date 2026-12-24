package main

import (
	"bufio"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"
)

// ageHeader starts every age file (an encrypted Raft snapshot); a plain
// Nomad snapshot is a gzip archive.
const ageHeader = "age-encryption.org/v1"

// cmdSnapshot: flotila snapshot keygen|encrypt|decrypt|check|copy-binary,
// the age (X25519) tools of the Raft snapshot job and bootstrap.sh: the
// job encrypts each snapshot to the operator's public key (recipient)
// before restic stores it, so the backup repository's password alone
// (which the control plane holds) does not open it. The files are the
// standard age format: `age -d -i key.txt` decrypts them as well.
func cmdSnapshot(args []string) error {
	usage := errors.New("usage: flotila snapshot keygen [-o FILE] | encrypt -r RECIPIENT [-o OUT] [IN] | decrypt -i IDENTITY [-o OUT] [IN] | check [IN] | copy-binary PATH")
	if len(args) < 1 {
		return usage
	}
	sub, rest := args[0], args[1:]
	fs := flag.NewFlagSet("snapshot "+sub, flag.ContinueOnError)
	out, recipient, identity := new(string), new(string), new(string)
	switch sub {
	case "encrypt":
		recipient = fs.String("r", "", "the age recipient (age1...) to encrypt to")
		out = fs.String("o", "", "write to this file instead of stdout")
	case "decrypt":
		identity = fs.String("i", "", "the age identity file (AGE-SECRET-KEY-1...)")
		out = fs.String("o", "", "write to this file instead of stdout")
	case "keygen":
		out = fs.String("o", "", "write to this new file (mode 0600) instead of stdout")
	case "check", "copy-binary":
	default:
		return usage
	}
	pos, err := parseInterleaved(fs, rest)
	if err != nil {
		return err
	}
	switch sub {
	case "keygen":
		return snapshotKeygen(*out)
	case "copy-binary":
		if len(pos) != 1 {
			return usage
		}
		return copySelf(pos[0])
	}
	in, closeIn, err := openInput(pos)
	if err != nil {
		return err
	}
	defer closeIn()
	switch sub {
	case "check":
		enc, err := isEncrypted(bufio.NewReader(in))
		if err != nil {
			return err
		}
		if enc {
			fmt.Println("encrypted")
		} else {
			fmt.Println("plain")
		}
		return nil
	case "encrypt":
		r, err := age.ParseX25519Recipient(strings.TrimSpace(*recipient))
		if err != nil {
			return fmt.Errorf("-r: %w", err)
		}
		return writeOutput(*out, func(w io.Writer) error { return encryptTo(w, in, r) })
	default: // decrypt
		if *identity == "" {
			return errors.New("decrypt needs -i IDENTITY")
		}
		ids, err := readIdentities(*identity)
		if err != nil {
			return err
		}
		return writeOutput(*out, func(w io.Writer) error { return decryptWith(w, in, ids...) })
	}
}

// snapshotKeygen writes a new identity in age-keygen's format: comments
// with the creation time and the public key, then the secret key.
func snapshotKeygen(out string) error {
	id, err := age.GenerateX25519Identity()
	if err != nil {
		return err
	}
	text := fmt.Sprintf("# created: %s\n# public key: %s\n%s\n", time.Now().UTC().Format(time.RFC3339), id.Recipient(), id)
	if out == "" {
		_, err = os.Stdout.WriteString(text)
		return err
	}
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(text); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "public key:", id.Recipient())
	return nil
}

func encryptTo(w io.Writer, in io.Reader, r age.Recipient) error {
	wc, err := age.Encrypt(w, r)
	if err != nil {
		return err
	}
	if _, err := io.Copy(wc, in); err != nil {
		return err
	}
	return wc.Close()
}

func decryptWith(w io.Writer, in io.Reader, ids ...age.Identity) error {
	r, err := age.Decrypt(in, ids...)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, r)
	return err
}

func readIdentities(path string) ([]age.Identity, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	ids, err := age.ParseIdentities(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return ids, nil
}

// isEncrypted peeks at the start of a snapshot without consuming it.
func isEncrypted(r *bufio.Reader) (bool, error) {
	b, err := r.Peek(len(ageHeader))
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	return bytes.Equal(b, []byte(ageHeader)), nil
}

func openInput(pos []string) (io.Reader, func(), error) {
	switch len(pos) {
	case 0:
		return os.Stdin, func() {}, nil
	case 1:
		if pos[0] == "-" {
			return os.Stdin, func() {}, nil
		}
		f, err := os.Open(pos[0])
		if err != nil {
			return nil, nil, err
		}
		return f, func() { f.Close() }, nil
	}
	return nil, nil, errors.New("one input file at most")
}

// writeOutput writes to stdout, or to a file created next to out and
// renamed over it only once complete (never a half-written snapshot).
func writeOutput(out string, write func(io.Writer) error) error {
	if out == "" || out == "-" {
		bw := bufio.NewWriter(os.Stdout)
		if err := write(bw); err != nil {
			return err
		}
		return bw.Flush()
	}
	tmp, err := os.CreateTemp(filepath.Dir(out), "."+filepath.Base(out)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	bw := bufio.NewWriter(tmp)
	if err := write(bw); err != nil {
		tmp.Close()
		return err
	}
	if err := bw.Flush(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), out)
}

// copySelf copies this binary to path (the snapshot job's restic task
// runs it from the shared alloc directory: the flotila image has no shell).
func copySelf(path string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	src, err := os.Open(self)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return err
	}
	return dst.Close()
}
