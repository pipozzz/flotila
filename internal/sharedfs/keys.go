package sharedfs

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// SetKeys puts the bucket's keys into the settings JuiceFS made for each volume.
// Its mounts read them again every few seconds and go on with the new ones. A
// volume that was never mounted has none yet; it is formatted with the keys of
// Init. To be repeated: a volume may be formatted at this moment.
func (s *Store) SetKeys(ctx context.Context, data S3) error {
	rows, err := s.DB.Query(ctx, `select v.name from flotila.volumes v join pg_tables t on t.schemaname = v.name and t.tablename = 'jfs_setting' where v.deleted_at is null`)
	if err != nil {
		return err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	var errs []error
	for _, v := range names {
		var old string
		err := s.DB.QueryRow(ctx, "select value from "+ident(v)+".jfs_setting where name = 'format'").Scan(&old)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		next := ""
		if err == nil {
			next, err = withKeys(old, data.AccessKey, data.SecretKey)
		}
		if err == nil && next != old {
			_, err = s.DB.Exec(ctx, "update "+ident(v)+".jfs_setting set value = $1 where name = 'format' and value = $2", next, old)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("the bucket's keys of shared volume %s: %w", v, err))
		}
	}
	return errors.Join(errs...)
}

// withKeys changes the keys in a JuiceFS format, everything else stays as it
// is. JuiceFS seals the secrets in it with the volume's own UUID.
func withKeys(format, access, secret string) (string, error) {
	var f map[string]json.RawMessage
	if err := json.Unmarshal([]byte(format), &f); err != nil {
		return "", err
	}
	str := func(k string) (v string) { json.Unmarshal(f[k], &v); return }
	var sealed bool
	json.Unmarshal(f["KeyEncrypted"], &sealed)
	if str("UUID") == "" || !sealed {
		return "", errors.New("its settings are of an unknown kind")
	}
	key := md5.Sum([]byte(str("UUID")))
	b, err := aes.NewCipher(key[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(b)
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(str("SecretKey"))
	if err != nil || len(raw) < gcm.NonceSize() {
		return "", errors.New("its settings are of an unknown kind")
	}
	was, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	if err != nil { // what is written must be readable the same way
		return "", errors.New("its settings are of an unknown kind")
	}
	if str("AccessKey") == access && string(was) == secret {
		return format, nil
	}
	nonce := make([]byte, gcm.NonceSize())
	rand.Read(nonce)
	f["AccessKey"], _ = json.Marshal(access)
	f["SecretKey"], _ = json.Marshal(base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, []byte(secret), nil)))
	out, err := json.Marshal(f)
	return string(out), err
}
