package sharedfs

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"encoding/base64"
	"encoding/json"
	"testing"
)

func TestWithKeys(t *testing.T) {
	const uuid = "6b0452fc-0502-404c-b163-c9ab577ec766"
	key := md5.Sum([]byte(uuid))
	b, _ := aes.NewCipher(key[:])
	gcm, _ := cipher.NewGCM(b)
	nonce := make([]byte, 12)
	format := `{"AccessKey":"old","BlockSize":4096,"EncryptKey":"sealed","KeyEncrypted":true,"SecretKey":"` +
		base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, []byte("s1"), nil)) + `","UUID":"` + uuid + `"}`
	if same, err := withKeys(format, "old", "s1"); err != nil || same != format {
		t.Fatal(same, err)
	}
	out, err := withKeys(format, "new", "s2")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		AccessKey, SecretKey, EncryptKey, UUID string
		BlockSize                              int
		KeyEncrypted                           bool
	}
	json.Unmarshal([]byte(out), &f)
	raw, _ := base64.StdEncoding.DecodeString(f.SecretKey)
	s, err := gcm.Open(nil, raw[:12], raw[12:], nil)
	if err != nil || string(s) != "s2" || f.AccessKey != "new" || f.EncryptKey != "sealed" || f.BlockSize != 4096 || !f.KeyEncrypted || f.UUID != uuid {
		t.Errorf("%q %v in %s", s, err, out)
	}
	for _, bad := range []string{`{"UUID":"x","SecretKey":"plain"}`, `{"UUID":"other","KeyEncrypted":true,"SecretKey":"` + f.SecretKey + `"}`} {
		if out, err := withKeys(bad, "a", "b"); err == nil {
			t.Error("changed settings it cannot read:", out)
		}
	}
}
