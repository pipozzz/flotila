package app

// Data masking: rules a database's copies (preview data, environment
// copies, clones with mask) run after the restore, so personal data does
// not reach less protected places. The SQL is deterministic per value
// (the same email masks to the same address), so joins and uniqueness of
// non-null values mostly survive.

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// MaskRule masks one column (or empties one table: truncate).
type MaskRule struct {
	Table  string `json:"table"`            // table or schema.table
	Column string `json:"column,omitempty"` // not for truncate
	// Rule: null, fixed:<value>, email, hash, name, phone or truncate.
	Rule string `json:"rule"`
}

// MaskingKinds are the engines with masking.
var MaskingKinds = []string{"postgres", "mysql", "mariadb"}

// MaskRules are the rule names (fixed: takes a value).
var MaskRules = []string{"null", "fixed:", "email", "hash", "name", "phone", "truncate"}

const maskRulesMax = 200

var maskIdentRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_$]{0,62}$`)

func validMaskRules(kind string, rules []MaskRule) []error {
	if len(rules) == 0 {
		return nil
	}
	var errs []error
	if !containsStr(MaskingKinds, kind) {
		return []error{fmt.Errorf("masking: only postgres, mysql and mariadb, not %s", kind)}
	}
	if len(rules) > maskRulesMax {
		errs = append(errs, fmt.Errorf("masking: at most %d rules", maskRulesMax))
	}
	seen := map[string]bool{}
	for i, r := range rules {
		at := fmt.Sprintf("masking[%d]", i)
		parts := strings.Split(r.Table, ".")
		if len(parts) > 2 || !maskIdentRe.MatchString(parts[0]) || (len(parts) == 2 && !maskIdentRe.MatchString(parts[1])) {
			errs = append(errs, fmt.Errorf("%s.table %q: a table name or schema.table", at, r.Table))
		}
		switch {
		case r.Rule == "truncate":
			if r.Column != "" {
				errs = append(errs, fmt.Errorf("%s: truncate empties the table, without a column", at))
			}
		case r.Rule == "null" || r.Rule == "email" || r.Rule == "hash" || r.Rule == "name" || r.Rule == "phone" || strings.HasPrefix(r.Rule, "fixed:"):
			if !maskIdentRe.MatchString(r.Column) {
				errs = append(errs, fmt.Errorf("%s.column %q: a column name", at, r.Column))
			}
			if len(r.Rule) > 206 {
				errs = append(errs, fmt.Errorf("%s.rule: a fixed value of at most 200 characters", at))
			}
		default:
			errs = append(errs, fmt.Errorf("%s.rule %q: one of null, fixed:<value>, email, hash, name, phone, truncate", at, r.Rule))
		}
		key := r.Table + "." + r.Column
		if seen[key] {
			errs = append(errs, fmt.Errorf("%s: %s has a rule already", at, strings.TrimSuffix(key, ".")))
		}
		seen[key] = true
	}
	return errs
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// quoteIdent quotes a (schema.)name for the engine; names are validated
// identifiers.
func quoteIdent(kind, name string) string {
	parts := strings.Split(name, ".")
	for i, p := range parts {
		if kind == "postgres" {
			parts[i] = `"` + p + `"`
		} else {
			parts[i] = "`" + p + "`"
		}
	}
	return strings.Join(parts, ".")
}

func quoteLiteral(s string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), "'", "''") + "'"
}

// MaskSQL is the statement of one rule.
func MaskSQL(kind string, r MaskRule) (string, error) {
	t := quoteIdent(kind, r.Table)
	if r.Rule == "truncate" {
		if kind == "postgres" {
			return "TRUNCATE " + t + " CASCADE", nil
		}
		return "DELETE FROM " + t, nil // TRUNCATE refuses tables other tables reference
	}
	c := quoteIdent(kind, r.Column)
	var expr string
	pg := kind == "postgres"
	switch {
	case r.Rule == "null":
		return fmt.Sprintf("UPDATE %s SET %s = NULL", t, c), nil
	case strings.HasPrefix(r.Rule, "fixed:"):
		v := strings.TrimPrefix(r.Rule, "fixed:")
		if pg {
			return fmt.Sprintf("UPDATE %s SET %s = %s WHERE %s IS NOT NULL", t, c, strings.ReplaceAll(quoteLiteral(v), `\\`, `\`), c), nil
		}
		return fmt.Sprintf("UPDATE %s SET %s = %s WHERE %s IS NOT NULL", t, c, quoteLiteral(v), c), nil
	case r.Rule == "email" && pg:
		expr = fmt.Sprintf(`'user+' || left(md5(%s::text), 10) || '@example.com'`, c)
	case r.Rule == "email":
		expr = fmt.Sprintf(`CONCAT('user+', LEFT(MD5(%s), 10), '@example.com')`, c)
	case r.Rule == "hash" && pg:
		expr = fmt.Sprintf(`md5(%s::text)`, c)
	case r.Rule == "hash":
		expr = fmt.Sprintf(`MD5(%s)`, c)
	case r.Rule == "name" && pg:
		expr = fmt.Sprintf(`'Person ' || upper(left(md5(%s::text), 6))`, c)
	case r.Rule == "name":
		expr = fmt.Sprintf(`CONCAT('Person ', UPPER(LEFT(MD5(%s), 6)))`, c)
	case r.Rule == "phone" && pg:
		expr = fmt.Sprintf(`'+1555' || lpad(((('x' || left(md5(%s::text), 7))::bit(28)::int) %% 10000000)::text, 7, '0')`, c)
	case r.Rule == "phone":
		expr = fmt.Sprintf(`CONCAT('+1555', LPAD(CONV(LEFT(MD5(%s), 7), 16, 10) %% 10000000, 7, '0'))`, c)
	default:
		return "", errors.New("unknown rule " + r.Rule)
	}
	return fmt.Sprintf("UPDATE %s SET %s = %s WHERE %s IS NOT NULL", t, c, expr, c), nil
}

// CountSQL counts the rows a rule touches (the dry run).
func CountSQL(kind string, r MaskRule) string {
	t := quoteIdent(kind, r.Table)
	if r.Rule == "truncate" {
		return "SELECT count(*) FROM " + t
	}
	return fmt.Sprintf("SELECT count(*) FROM %s WHERE %s IS NOT NULL", t, quoteIdent(kind, r.Column))
}
