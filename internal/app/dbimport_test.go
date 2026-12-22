package app

import (
	"strings"
	"testing"
)

func TestParseImportURL(t *testing.T) {
	for _, c := range []struct {
		kind, url, redacted string
		check               func(*ImportSource) bool
	}{
		{"postgres", "postgres://alice:s3cr%40t@db.example.com:6543/shop?sslmode=require", "postgres://alice:***@db.example.com:6543/shop?sslmode=require",
			func(s *ImportSource) bool {
				return s.Password == "s3cr@t" && s.Port == 6543 && s.Host == "db.example.com"
			}},
		// An unescaped @ and / in the password.
		{"postgres", "postgresql://bob:p@ss/w0rd@10.0.0.5/app", "postgresql://bob:***@10.0.0.5/app",
			func(s *ImportSource) bool { return s.Password == "p@ss/w0rd" && s.Port == 5432 && s.DB == "app" }},
		{"mysql", "mysql://root:pw@[::1]:3307/shop?ssl-mode=required", "mysql://root:***@[::1]:3307/shop?ssl-mode=REQUIRED",
			func(s *ImportSource) bool {
				return s.Host == "::1" && s.Port == 3307 && s.Query.Get("ssl-mode") == "REQUIRED"
			}},
		{"mongodb", "mongodb://u:p@h1:27017,h2:27018/shop?replicaSet=rs0", "mongodb://u:***@h1:27017,h2:27018/shop?authSource=shop&replicaSet=rs0",
			func(s *ImportSource) bool {
				return s.Hosts == "h1:27017,h2:27018" && s.Query.Get("authSource") == "shop"
			}},
		{"mongodb", "mongodb+srv://u:p@cluster0.example.net/shop?authSource=admin", "mongodb+srv://u:***@cluster0.example.net/shop?authSource=admin", nil},
		{"redis", "rediss://:pw@cache.example.com:6380/2?skip_verify=true", "rediss://:***@cache.example.com:6380/2?skip_verify=true",
			func(s *ImportSource) bool {
				return s.TLS && s.Insecure && s.DB == "2" && s.User == "" && s.Password == "pw"
			}},
		{"valkey", "redis://cache", "redis://cache/0", func(s *ImportSource) bool { return s.DB == "0" && s.Port == 6379 && !s.TLS }},
	} {
		s, err := ParseImportURL(c.kind, c.url)
		if err != nil {
			t.Errorf("%s: %v", c.url, err)
			continue
		}
		if got := s.Redacted(); got != c.redacted {
			t.Errorf("%s: redacted %q, want %q", c.url, got, c.redacted)
		}
		if c.check != nil && !c.check(s) {
			t.Errorf("%s: %+v", c.url, s)
		}
	}
	for _, c := range []struct{ kind, url, want string }{
		{"postgres", "", "required"},
		{"postgres", "mysql://u:p@h/db", "want postgres://"},
		{"postgres", "postgres://u:topsecret@h/db?password=x", `parameter "password"`},
		{"postgres", "postgres://u:topsecret@h/db?sslkey=/etc/x", `parameter "sslkey"`},
		{"postgres", "postgres://u:topsecret@h", "database is required"},
		{"postgres", "postgres://u:topsecret@h1,h2/db", "one host"},
		{"postgres", "postgres://u:topsecret@h:99999/db", "port"},
		{"postgres", "postgres://u:topsecret@h;rm -rf/db", "spaces"},
		{"postgres", "postgres://u:topsecret@h$(id)/db", "a host"},
		{"mysql", "mysql://u:topsecret@h:3306", "required"},
		{"mysql", "mysql://u:topsecret@h/db?ssl-mode=maybe", "ssl-mode"},
		{"mongodb", "mongodb://u:topsecret@h", "database"},
		{"redis", "redis://:topsecret@h/x", "number"},
		{"clickhouse", "http://h", "import is for"},
	} {
		_, err := ParseImportURL(c.kind, c.url)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %s: %v, want %q", c.kind, c.url, err, c.want)
		}
		if err != nil && strings.Contains(err.Error(), "topsecret") {
			t.Errorf("%s: the error quotes the password: %v", c.url, err)
		}
	}
}

func TestImportEnv(t *testing.T) {
	s, err := ParseImportURL("postgres", "postgres://alice:pw@db:5433/shop?sslmode=require")
	if err != nil {
		t.Fatal(err)
	}
	env := s.Env("postgres")
	if env["SRC_PASSWORD"] != "pw" || env["SRC_URL"] != "postgresql://alice@db:5433/shop?sslmode=require" {
		t.Fatalf("%v", env)
	}
	s, _ = ParseImportURL("mongodb", "mongodb://u:pw@h1,h2/shop")
	if env := s.Env("mongodb"); env["SRC_URL"] != "mongodb://u@h1,h2/?authSource=shop" || env["SRC_DB"] != "shop" || strings.Contains(env["SRC_URL"], "pw") {
		t.Fatalf("%v", env)
	}
	s, _ = ParseImportURL("mariadb", "mysql://u:pw@h/shop?ssl-mode=VERIFY_CA")
	if env := s.Env("mariadb"); env["SRC_SSL"] != "--ssl --ssl-verify-server-cert" || env["SRC_PORT"] != "3306" {
		t.Fatalf("%v", env)
	}
	if env := s.Env("mysql"); env["SRC_SSL"] != "--ssl-mode=VERIFY_CA" {
		t.Fatalf("%v", env)
	}
	s, _ = ParseImportURL("redis", "rediss://default:pw@h:6380/1")
	if env := s.Env("redis"); env["SRC_TLS"] != "--tls" || env["SRC_USER"] != "default" || env["SRC_DB"] != "1" {
		t.Fatalf("%v", env)
	}
}

func TestRedactSecrets(t *testing.T) {
	got := RedactSecrets("auth failed for p@ss/w and p%40ss%2Fw; ok", "p@ss/w", "")
	if strings.Contains(got, "p@ss") || strings.Contains(got, "p%40ss") || !strings.Contains(got, "ok") {
		t.Fatal(got)
	}
}
