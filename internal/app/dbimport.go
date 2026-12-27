package app

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ImportKinds can be filled from an external database by URL (POST
// /api/addons/{id}/import): a dump with the kind's own client tools, loaded
// like a restore.
var ImportKinds = []string{"postgres", "mysql", "mariadb", "mongodb", "redis", "valkey"}

// ImportSource is an external database's URL taken apart. Password is
// the only secret: it goes into the import job's own variable and is
// never stored with the run, logged or returned (Redacted leaves it out).
type ImportSource struct {
	Scheme   string
	Hosts    string // host[:port], comma-separated for a MongoDB replica set
	Host     string // the first host
	Port     int
	User     string
	Password string
	DB       string     // database (a number for redis)
	Query    url.Values // the allowed parameters
	TLS      bool       // redis: rediss://
	Insecure bool       // redis: skip_verify=true
}

// importSchemes are the URL schemes per kind.
var importSchemes = map[string][]string{
	"postgres": {"postgres", "postgresql"},
	"mysql":    {"mysql", "mariadb"},
	"mariadb":  {"mysql", "mariadb"},
	"mongodb":  {"mongodb", "mongodb+srv"},
	"redis":    {"redis", "rediss", "valkey", "valkeys"},
	"valkey":   {"redis", "rediss", "valkey", "valkeys"},
}

// importParams are the query parameters each kind accepts (others are
// refused: they could name files or credentials of their own).
var importParams = map[string][]string{
	"postgres": {"sslmode", "connect_timeout", "target_session_attrs", "application_name"},
	"mysql":    {"ssl-mode"},
	"mariadb":  {"ssl-mode"},
	"mongodb": {"authSource", "authMechanism", "tls", "ssl", "tlsInsecure", "tlsAllowInvalidCertificates", "replicaSet",
		"readPreference", "directConnection", "retryWrites", "appName", "readConcernLevel", "connectTimeoutMS"},
	"redis":  {"skip_verify"},
	"valkey": {"skip_verify"},
}

var (
	importHostRe  = regexp.MustCompile(`^(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9]([A-Za-z0-9.-]{0,252}[A-Za-z0-9])?)(:[0-9]{1,5})?$`)
	importUserRe  = regexp.MustCompile(`^[^\x00-\x1f\x7f]{1,128}$`)
	importDBRe    = regexp.MustCompile(`^[A-Za-z0-9_$.-]{1,64}$`)
	importValueRe = regexp.MustCompile(`^[A-Za-z0-9_.:,-]{1,64}$`)
	importSSLMode = []string{"DISABLED", "PREFERRED", "REQUIRED", "VERIFY_CA", "VERIFY_IDENTITY"}
)

// ParseImportURL takes an external database's URL apart for kind. Its
// errors never quote the URL (it holds the password).
func ParseImportURL(kind, raw string) (*ImportSource, error) {
	schemes, ok := importSchemes[kind]
	if !ok {
		return nil, fmt.Errorf("import is for %s, not %s", strings.Join(ImportKinds, ", "), kind)
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("url: the external database's URL is required")
	}
	if len(raw) > 2048 || strings.ContainsAny(raw, "\x00\r\n\t ") {
		return nil, errors.New("url: too long, or contains spaces or control characters")
	}
	scheme, rest, ok := strings.Cut(raw, "://")
	scheme = strings.ToLower(scheme)
	if !ok || !slices.Contains(schemes, scheme) {
		return nil, fmt.Errorf("url: want %s://user:password@host:port/database", schemes[0])
	}
	src := &ImportSource{Scheme: scheme, Query: url.Values{}}
	head, query, _ := strings.Cut(rest, "?")
	// The password may hold an unescaped @ or /: the host starts after
	// the last @ before the path.
	at := strings.LastIndex(head, "@")
	hostPath := head
	if at >= 0 {
		info := head[:at]
		hostPath = head[at+1:]
		user, pass, hasPass := strings.Cut(info, ":")
		src.User = unescapeImport(user)
		if hasPass {
			src.Password = unescapeImport(pass)
		}
		if src.User != "" && !importUserRe.MatchString(src.User) {
			return nil, errors.New("url: the user name is too long or holds control characters")
		}
	}
	hosts, path, _ := strings.Cut(hostPath, "/")
	if hosts == "" {
		return nil, errors.New("url: no host")
	}
	list := strings.Split(hosts, ",")
	if len(list) > 1 && kind != "mongodb" {
		return nil, errors.New("url: one host (several only for a MongoDB replica set)")
	}
	for _, h := range list {
		if !importHostRe.MatchString(h) {
			return nil, errors.New("url: a host is a name or an address with an optional :port")
		}
	}
	src.Hosts = hosts
	src.Host, src.Port = list[0], Kinds[kind].Port
	if i := strings.LastIndex(list[0], ":"); i >= 0 && !strings.HasSuffix(list[0], "]") {
		p, err := strconv.Atoi(list[0][i+1:])
		if err != nil || p < 1 || p > 65535 {
			return nil, errors.New("url: the port is 1-65535")
		}
		src.Host, src.Port = list[0][:i], p
	}
	src.Host = strings.Trim(src.Host, "[]")
	if scheme == "mongodb+srv" && (len(list) > 1 || strings.Contains(list[0], ":")) {
		return nil, errors.New("url: mongodb+srv:// takes one host name without a port")
	}
	src.DB = unescapeImport(strings.TrimSuffix(path, "/"))
	if src.DB != "" && !importDBRe.MatchString(src.DB) {
		return nil, errors.New("url: the database name is letters, digits and _ $ . - (up to 64)")
	}
	q, err := url.ParseQuery(query)
	if err != nil {
		return nil, errors.New("url: the query parameters do not parse")
	}
	for k, vs := range q {
		if !slices.Contains(importParams[kind], k) {
			return nil, fmt.Errorf("url: parameter %q is not supported here (allowed: %s)", k, strings.Join(importParams[kind], ", "))
		}
		if len(vs) != 1 || !importValueRe.MatchString(vs[0]) {
			return nil, fmt.Errorf("url: parameter %s takes one simple value", k)
		}
		src.Query.Set(k, vs[0])
	}
	switch kind {
	case "postgres":
		if src.User == "" {
			return nil, errors.New("url: a user is required (postgres://user:password@host/database)")
		}
		if src.DB == "" {
			return nil, errors.New("url: the database is required (postgres://user:password@host/database)")
		}
	case "mysql", "mariadb":
		if src.User == "" || src.DB == "" {
			return nil, errors.New("url: a user and a database are required (mysql://user:password@host:3306/database)")
		}
		if m := src.Query.Get("ssl-mode"); m != "" {
			m = strings.ToUpper(m)
			if !slices.Contains(importSSLMode, m) {
				return nil, fmt.Errorf("url: ssl-mode is one of %s", strings.Join(importSSLMode, ", "))
			}
			src.Query.Set("ssl-mode", m)
		}
	case "mongodb":
		if src.DB == "" {
			return nil, errors.New("url: the database to import is required (mongodb://user:password@host:27017/database)")
		}
		// A database in the URL is also where the user signs in, unless
		// authSource says otherwise: keep that when the path goes.
		if src.User != "" && src.Query.Get("authSource") == "" {
			src.Query.Set("authSource", src.DB)
		}
	case "redis", "valkey":
		if src.DB == "" {
			src.DB = "0"
		}
		if n, err := strconv.Atoi(src.DB); err != nil || n < 0 || n > 1000 {
			return nil, errors.New("url: a redis database is a number (redis://:password@host:6379/0)")
		}
		src.TLS = scheme == "rediss" || scheme == "valkeys"
		switch src.Query.Get("skip_verify") {
		case "", "false":
		case "true":
			src.Insecure = true
		default:
			return nil, errors.New("url: skip_verify is true or false")
		}
	}
	return src, nil
}

func unescapeImport(s string) string {
	if u, err := url.PathUnescape(s); err == nil {
		return u
	}
	return s
}

// Redacted is the URL without its password, safe to keep and show.
func (s *ImportSource) Redacted() string {
	var b strings.Builder
	b.WriteString(s.Scheme + "://")
	if s.User != "" {
		b.WriteString(url.User(s.User).String())
		if s.Password != "" {
			b.WriteString(":***")
		}
		b.WriteString("@")
	} else if s.Password != "" {
		b.WriteString(":***@")
	}
	b.WriteString(s.Hosts)
	if s.DB != "" {
		b.WriteString("/" + url.PathEscape(s.DB))
	}
	if len(s.Query) > 0 {
		b.WriteString("?" + s.Query.Encode())
	}
	return b.String()
}

// Env is what the import job's variable holds about the source:
// SRC_PASSWORD and the rest the kind's dump needs.
func (s *ImportSource) Env(kind string) map[string]string {
	env := map[string]string{"SRC_PASSWORD": s.Password, "SRC_HOST": s.Host, "SRC_PORT": strconv.Itoa(s.Port),
		"SRC_USER": s.User, "SRC_DB": s.DB}
	switch kind {
	case "postgres":
		// A connection URI without the password (PGPASSWORD carries it).
		u := &url.URL{Scheme: "postgresql", User: url.User(s.User), Host: s.Hosts, Path: "/" + s.DB, RawQuery: s.Query.Encode()}
		env["SRC_URL"] = u.String()
	case "mongodb":
		// The database goes as --db, the password through a config file.
		u := s.Scheme + "://"
		if s.User != "" {
			u += url.User(s.User).String() + "@"
		}
		u += s.Hosts + "/"
		if len(s.Query) > 0 {
			u += "?" + s.Query.Encode()
		}
		env["SRC_URL"] = u
	case "mysql", "mariadb":
		env["SRC_SSL"] = importSSLFlags(kind, s.Query.Get("ssl-mode"))
	case "redis", "valkey":
		var f []string
		if s.TLS {
			f = append(f, "--tls")
		}
		if s.Insecure {
			f = append(f, "--insecure")
		}
		env["SRC_TLS"] = strings.Join(f, " ")
	}
	return env
}

// importSSLFlags are the client's TLS options for an ssl-mode.
func importSSLFlags(kind, mode string) string {
	if mode == "" {
		return ""
	}
	if kind == "mysql" {
		return "--ssl-mode=" + mode
	}
	switch mode { // mariadb's client
	case "DISABLED":
		return "--skip-ssl"
	case "VERIFY_CA", "VERIFY_IDENTITY":
		return "--ssl --ssl-verify-server-cert"
	default:
		return "--ssl --skip-ssl-verify-server-cert"
	}
}

// RedactSecrets replaces each secret (and its URL-escaped form) in text.
func RedactSecrets(text string, secrets ...string) string {
	for _, s := range secrets {
		if s == "" {
			continue
		}
		text = strings.ReplaceAll(text, s, "***")
		for _, e := range []string{url.QueryEscape(s), url.PathEscape(s)} {
			if e != s {
				text = strings.ReplaceAll(text, e, "***")
			}
		}
	}
	return text
}
