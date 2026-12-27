package server

// Data masking (app/masking.go): a source database's rules run on its
// copies right after their restore: preview data and environment copies
// with data (previewdata.go), and restores with "mask" (clones). The
// rules of the source apply, since it is the source that knows which of
// its columns are personal. A failed restore is masked too: whatever it
// wrote is real data.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	maskTimeout = 15 * time.Minute
	maskLease   = maskTimeout + 5*time.Minute
)

// maskSQL is the rules' statements, in order.
func maskSQL(kind string, rules []app.MaskRule) ([]string, error) {
	var out []string
	for _, r := range rules {
		q, err := app.MaskSQL(kind, r)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, nil
}

// applyMasking runs rules in d's primary, in one transaction.
func (s *Server) applyMasking(ctx context.Context, d *app.Database, rules []app.MaskRule) error {
	if len(rules) == 0 {
		return nil
	}
	sql, err := maskSQL(d.Kind, rules)
	if err != nil {
		return err
	}
	al, err := s.primaryAlloc(d)
	if err != nil {
		return err
	}
	db := app.EngineDB(d.Kind, d.Name)
	switch d.Kind {
	case "postgres":
		// One -c with several statements is one transaction.
		_, err = s.execOutFor(ctx, al, d.Kind, []string{"psql", "-h", "/var/run/postgresql", "-U", app.DBUser, "-d", db, "-qAt", "-v", "ON_ERROR_STOP=1",
			"-c", strings.Join(sql, ";\n")}, maskTimeout)
	case "mysql", "mariadb":
		pw, perr := s.store.DBPassword(d.ID)
		if perr != nil {
			return perr
		}
		script := "SET FOREIGN_KEY_CHECKS=0;\nSTART TRANSACTION;\n" + strings.Join(sql, ";\n") + ";\nCOMMIT;"
		_, err = s.execOutFor(ctx, al, d.Kind, []string{"env", "MYSQL_PWD=" + pw, d.Kind, myCharset, "-uroot", db, "-e", script}, maskTimeout)
	default:
		return fmt.Errorf("%s has no masking", d.Kind)
	}
	return err
}

// maskCopy runs the source's rules on the copy of a fill; how many ran.
func (s *Server) maskCopy(rec *store.PreviewData) (int, error) {
	src, err := s.store.GetDB(rec.Source)
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil // nothing to know rules from
	} else if err != nil {
		return 0, err
	}
	if len(src.Masking) == 0 {
		return 0, nil
	}
	d, err := s.store.GetDB(rec.DB)
	if err != nil {
		return 0, err
	}
	if d.Kind != src.Kind {
		return 0, fmt.Errorf("the copy is %s, the source %s", d.Kind, src.Kind)
	}
	ctx, cancel := context.WithTimeout(context.Background(), maskTimeout)
	defer cancel()
	if err := s.applyMasking(ctx, d, src.Masking); err != nil {
		return 0, err
	}
	return len(src.Masking), nil
}

// maskingCheck is one rule's dry run.
type maskingCheck struct {
	app.MaskRule
	Rows    *int64 `json:"rows,omitempty"` // rows it would change (null: unknown)
	Warning string `json:"warning,omitempty"`
}

// checkMasking: POST /api/addons/{name}/masking/check [{"masking": rules}]
// counts the rows each rule (the body's, else the stored ones) would
// touch in this database; unknown tables or columns are warnings.
func (s *Server) checkMasking(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	var b struct {
		Masking *[]app.MaskRule `json:"masking"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&b); err != nil && !errors.Is(err, io.EOF) {
		httpErr(w, 400, err)
		return
	}
	rules := d.Masking
	if b.Masking != nil {
		rules = *b.Masking
		probe := *d
		probe.Masking = rules
		if err := probe.Validate(); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	if !slices.Contains(app.MaskingKinds, d.Kind) {
		httpErr(w, 422, fmt.Errorf("masking is for postgres, mysql and mariadb, not %s", d.Kind))
		return
	}
	al, err := s.primaryAlloc(d)
	if err != nil {
		httpErr(w, 409, err)
		return
	}
	db := app.EngineDB(d.Kind, d.Name)
	out := []maskingCheck{}
	for _, rule := range rules {
		c := maskingCheck{MaskRule: rule}
		q := app.CountSQL(d.Kind, rule)
		var res string
		if d.Kind == "postgres" {
			res, err = s.psql(r.Context(), d, al, q)
		} else {
			pw, perr := s.store.DBPassword(d.ID)
			if perr != nil {
				httpErr(w, 500, perr)
				return
			}
			res, err = s.execOut(r.Context(), al, d.Kind, []string{"env", "MYSQL_PWD=" + pw, d.Kind, myCharset, "-uroot", db, "-N", "-B", "-e", q})
		}
		if err != nil {
			c.Warning = firstLine(err.Error())
		} else if n, perr := strconv.ParseInt(strings.TrimSpace(res), 10, 64); perr == nil {
			c.Rows = &n
		}
		out = append(out, c)
	}
	writeJSON(w, map[string]any{"addon": d.ID, "checks": out})
}
