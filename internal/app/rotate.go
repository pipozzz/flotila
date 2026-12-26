package app

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

// Secret rotation (#792): a generated env value (an API key the app
// checks, a session secret) is replaced by a new random one of the same
// shape: its length, alphabet and a prefix like "sk_" are inferred from
// the current value, or a format is given. Nothing here logs or returns
// a value; errors name the reason only.

// SecretFormat is the shape of a generated secret: Prefix (kept as it
// is), then Length characters of Charset.
type SecretFormat struct {
	Prefix  string
	Charset string // one of SecretCharsets
	Length  int    // characters after the prefix (base64: with padding)
	bytes   int    // base64: the decoded size (0: Length/4*3)
}

// SecretCharsets: the alphabets a rotated value can use.
var SecretCharsets = []string{"hex", "HEX", "alnum", "digits", "base64", "base64url", "uuid"}

const (
	minSecretLen     = 8
	maxSecretLen     = 4096
	defaultSecretLen = 32
	uuidLen          = 36
)

var (
	// rotatePrefixRe: a prefix of up to 3 words of one case ended by _ or
	// - ("sk_", "sk_live_", "myapp-", "APP_"); the rest is the random part.
	// Kept only when short (12 characters), the rest at least twice as
	// long and plain letters and digits: the start of a random base64url
	// value can look the same, and keeping it would keep part of the old
	// secret.
	rotatePrefixRe = regexp.MustCompile(`^(?:(?:[a-z][a-z0-9]{0,9}|[A-Z][A-Z0-9]{0,9})[_-]){1,3}`)
	uuidRe         = regexp.MustCompile(`^(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	hexRe          = regexp.MustCompile(`^[0-9a-f]+$`)
	upperHexRe     = regexp.MustCompile(`^[0-9A-F]+$`)
	digitsRe       = regexp.MustCompile(`^[0-9]+$`)
	alnumRe        = regexp.MustCompile(`^[A-Za-z0-9]+$`)
	base64Re       = regexp.MustCompile(`^[A-Za-z0-9+/]+={0,2}$`)
	base64urlRe    = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// RotateRefusal says why the value of an env key cannot be rotated by
// generating a new one ("" when it can): references are resolved from
// elsewhere, sealed values are opened from flotila.yaml, external secrets
// live in their store. explicit: a format was given, which also allows
// values that look like a provider's credential (the caller knows best).
func RotateRefusal(v string, explicit bool) string {
	switch {
	case strings.Contains(v, "${{secret:"):
		return "it holds an external secret reference: rotate it in the secret store"
	case strings.Contains(v, "${{"):
		return "it holds a reference (${{…}}): the value comes from elsewhere"
	case strings.HasPrefix(v, "sealed:"):
		return "it holds a sealed value: seal a new one in flotila.yaml"
	case strings.Contains(v, "\n") || strings.Contains(v, "-----BEGIN"):
		return "it holds a key or certificate: rotate it by hand"
	}
	if !explicit {
		if kind := CredentialKind(v); kind != "" {
			return "it looks like " + kind + " issued by its provider: rotate it there, or give a format"
		}
	}
	return ""
}

// ParseSecretFormat reads "<charset>" or "<charset>:<length>" (e.g.
// "hex:64"); length 0 means the current value's or the default.
func ParseSecretFormat(s string) (SecretFormat, error) {
	cs, ls, hasLen := strings.Cut(strings.TrimSpace(s), ":")
	f := SecretFormat{Charset: cs}
	if !validCharset(cs) {
		return f, fmt.Errorf("format %q: one of %s, optionally :<length>", s, strings.Join(SecretCharsets, ", "))
	}
	if hasLen {
		n, err := strconv.Atoi(ls)
		if err != nil || n < minSecretLen || n > maxSecretLen {
			return f, fmt.Errorf("format %q: a length of %d-%d", s, minSecretLen, maxSecretLen)
		}
		if cs == "base64" && n%4 != 0 {
			return f, fmt.Errorf("format %q: a base64 length is a multiple of 4", s)
		}
		if cs == "uuid" && n != uuidLen {
			return f, fmt.Errorf("format %q: a uuid has %d characters", s, uuidLen)
		}
		f.Length = n
	}
	return f, nil
}

func validCharset(cs string) bool {
	for _, c := range SecretCharsets {
		if c == cs {
			return true
		}
	}
	return false
}

// InferSecretFormat works out the shape of a generated value: a prefix
// is kept when the rest is long and random-looking, the alphabet is the
// narrowest that holds the rest, the length stays.
func InferSecretFormat(v string) (SecretFormat, error) {
	if v == "" {
		return SecretFormat{Charset: "alnum", Length: defaultSecretLen}, nil
	}
	if uuidRe.MatchString(v) {
		return SecretFormat{Charset: "uuid", Length: uuidLen}, nil
	}
	prefix, body := "", v
	if p := rotatePrefixRe.FindString(v); p != "" && len(p) <= 12 && len(v)-len(p) >= max(16, 2*len(p)) && alnumRe.MatchString(v[len(p):]) {
		prefix, body = p, v[len(p):]
	}
	if len(body) < minSecretLen {
		return SecretFormat{}, fmt.Errorf("the value is too short (%d characters) to tell its format: give a format", len(body))
	}
	if len(body) > maxSecretLen {
		return SecretFormat{}, fmt.Errorf("the value is longer than %d characters: give a format", maxSecretLen)
	}
	f := SecretFormat{Prefix: prefix, Length: len(body)}
	switch {
	case digitsRe.MatchString(body):
		f.Charset = "digits"
	case hexRe.MatchString(body):
		f.Charset = "hex"
	case upperHexRe.MatchString(body):
		f.Charset = "HEX"
	case alnumRe.MatchString(body):
		f.Charset = "alnum"
	case base64Re.MatchString(body) && len(body)%4 == 0:
		b, err := base64.StdEncoding.DecodeString(body)
		if err != nil {
			return SecretFormat{}, errors.New("the value does not look like a generated secret (letters, digits, hex or base64): give a format")
		}
		f.Charset, f.bytes = "base64", len(b)
	case base64urlRe.MatchString(body):
		f.Charset = "base64url"
	default:
		return SecretFormat{}, errors.New("the value does not look like a generated secret (letters, digits, hex or base64): give a format")
	}
	return f, nil
}

// RotateFormat is the format a key's new value takes: given (its length
// from the current value when the same alphabet, else the default) or
// inferred. The prefix of the current value is kept either way when it
// has one.
func RotateFormat(cur, format string) (SecretFormat, error) {
	explicit := strings.TrimSpace(format) != ""
	if why := RotateRefusal(cur, explicit); why != "" {
		return SecretFormat{}, errors.New(why)
	}
	inferred, ierr := InferSecretFormat(cur)
	if !explicit {
		return inferred, ierr
	}
	f, err := ParseSecretFormat(format)
	if err != nil {
		return f, err
	}
	if ierr == nil {
		f.Prefix = inferred.Prefix
		if f.Length == 0 && inferred.Charset == f.Charset {
			f.Length, f.bytes = inferred.Length, inferred.bytes
		}
	}
	if f.Charset == "uuid" {
		f.Length = uuidLen
	}
	if f.Length == 0 {
		f.Length = defaultSecretLen
	}
	return f, nil
}

// Generate makes a new random value of the format (crypto/rand).
func (f SecretFormat) Generate() (string, error) {
	if f.Length < 1 || f.Length > maxSecretLen {
		return "", fmt.Errorf("length %d out of range", f.Length)
	}
	var body string
	switch f.Charset {
	case "uuid":
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		b[6] = b[6]&0x0f | 0x40
		b[8] = b[8]&0x3f | 0x80
		h := hex.EncodeToString(b)
		body = h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
	case "hex", "HEX":
		b := make([]byte, (f.Length+1)/2)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		body = hex.EncodeToString(b)[:f.Length]
		if f.Charset == "HEX" {
			body = strings.ToUpper(body)
		}
	case "base64":
		// Length is a multiple of 4: the bytes that give it, as many as
		// the current value has (its padding kept).
		nb := f.bytes
		if nb == 0 || (nb+2)/3*4 != f.Length {
			nb = f.Length / 4 * 3
		}
		b := make([]byte, nb)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		body = base64.StdEncoding.EncodeToString(b)
	case "base64url":
		b := make([]byte, (f.Length*3+3)/4)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		body = base64.RawURLEncoding.EncodeToString(b)[:f.Length]
	case "alnum":
		s, err := randomFrom("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789", f.Length)
		if err != nil {
			return "", err
		}
		body = s
	case "digits":
		s, err := randomFrom("0123456789", f.Length)
		if err != nil {
			return "", err
		}
		body = s
	default:
		return "", fmt.Errorf("unknown charset %q", f.Charset)
	}
	return f.Prefix + body, nil
}

// randomFrom: n characters of alphabet, uniformly.
func randomFrom(alphabet string, n int) (string, error) {
	max := big.NewInt(int64(len(alphabet)))
	b := make([]byte, n)
	for i := range b {
		k, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b[i] = alphabet[k.Int64()]
	}
	return string(b), nil
}

// RotateValues makes new values for keys of env (flat keys as the caller
// names them): the same format unless format is given. Errors name the
// key and the reason, never the value. A key env lacks is refused.
func RotateValues(env map[string]string, keys []string, format string) (map[string]string, error) {
	if len(keys) == 0 {
		return nil, errors.New("keys: at least one")
	}
	if len(keys) > 100 {
		return nil, errors.New("keys: at most 100")
	}
	out := map[string]string{}
	var errs []error
	for _, k := range keys {
		if _, dup := out[k]; dup {
			continue
		}
		cur, ok := env[k]
		if !ok {
			errs = append(errs, fmt.Errorf("%s: not set here", k))
			continue
		}
		f, err := RotateFormat(cur, format)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", k, err))
			continue
		}
		nv, err := f.Generate()
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", k, err))
			continue
		}
		out[k] = nv
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return out, nil
}
