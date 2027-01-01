package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
)

// cmdDBSchema: flotila addon schema DB [TABLE] [-schema S] [-q TEXT]
// [-limit N] [-json] lists a database's tables and views, or describes
// one table: columns, indexes, foreign keys and a view's definition.
func cmdDBSchema(args []string) error {
	fs := flag.NewFlagSet("addon schema", flag.ContinueOnError)
	schema := fs.String("schema", "", "postgres schema (default: all; for a table: public)")
	q := fs.String("q", "", "only tables whose name contains this")
	limit := fs.Int("limit", 200, "tables to list (1-1000)")
	database := fs.String("database", "", "a database inside the add-on (default: the main one)")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 1 || len(pos) > 2 {
		return usagef("addon schema: want DB [TABLE]")
	}
	id := pos[0]
	if strings.Count(id, "/") == 2 {
		id = strings.ReplaceAll(id, "/", "--")
	}
	table := ""
	if len(pos) == 2 {
		table = pos[1]
		// schema.table for postgres
		if *schema == "" {
			if s, t, ok := strings.Cut(table, "."); ok {
				*schema, table = s, t
			}
		}
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	v := url.Values{}
	if *database != "" {
		v.Set("database", *database)
	}
	if *schema != "" {
		v.Set("schema", *schema)
	}
	base := "/api/addons/" + url.PathEscape(id) + "/schema"
	if table != "" {
		v.Set("name", table)
		var d cliSchemaTable
		var raw json.RawMessage
		if err := c.doJSON("GET", base+"/table?"+v.Encode(), nil, &raw); err != nil {
			return err
		}
		if *asJSON {
			fmt.Println(string(raw))
			return nil
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			return err
		}
		printSchemaTable(d)
		return nil
	}
	if *q != "" {
		v.Set("q", *q)
	}
	v.Set("limit", fmt.Sprint(*limit))
	var raw json.RawMessage
	if err := c.doJSON("GET", base+"?"+v.Encode(), nil, &raw); err != nil {
		return err
	}
	if *asJSON {
		fmt.Println(string(raw))
		return nil
	}
	var o struct {
		Database string `json:"database"`
		Schemas  []struct {
			Name   string `json:"name"`
			Tables int    `json:"tables"`
			Views  int    `json:"views"`
		} `json:"schemas"`
		Tables    []cliSchemaRel `json:"tables"`
		Total     int            `json:"total"`
		Truncated bool           `json:"truncated"`
	}
	if err := json.Unmarshal(raw, &o); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "TABLE\tKIND\tROWS\tSIZE")
	for _, t := range o.Tables {
		name := t.Name
		if len(o.Schemas) > 1 || (len(o.Schemas) == 1 && o.Schemas[0].Name != "public" && o.Schemas[0].Name != o.Database) {
			name = t.Schema + "." + t.Name
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", name, t.Kind, schemaRows(t.Rows), schemaSize(t.Bytes))
	}
	tw.Flush()
	if o.Truncated {
		fmt.Printf("%d of %d shown (-q to filter, -limit for more)\n", len(o.Tables), o.Total)
	}
	return nil
}

type cliSchemaRel struct {
	Schema  string `json:"schema"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Rows    int64  `json:"rows"`
	Bytes   int64  `json:"bytes"`
	Comment string `json:"comment"`
}

type cliSchemaFK struct {
	Name       string   `json:"name"`
	Schema     string   `json:"schema"`
	Table      string   `json:"table"`
	Columns    []string `json:"columns"`
	RefSchema  string   `json:"ref_schema"`
	RefTable   string   `json:"ref_table"`
	RefColumns []string `json:"ref_columns"`
	OnUpdate   string   `json:"on_update"`
	OnDelete   string   `json:"on_delete"`
}

type cliSchemaTable struct {
	cliSchemaRel
	Columns []struct {
		Name     string  `json:"name"`
		Type     string  `json:"type"`
		Nullable bool    `json:"nullable"`
		Default  *string `json:"default"`
		Primary  bool    `json:"primary"`
		Extra    string  `json:"extra"`
	} `json:"columns"`
	Indexes []struct {
		Name    string   `json:"name"`
		Columns []string `json:"columns"`
		Unique  bool     `json:"unique"`
		Primary bool     `json:"primary"`
		Method  string   `json:"method"`
		Where   string   `json:"where"`
	} `json:"indexes"`
	ForeignKeys  []cliSchemaFK `json:"foreign_keys"`
	ReferencedBy []cliSchemaFK `json:"referenced_by"`
	Checks       []struct {
		Name       string `json:"name"`
		Definition string `json:"definition"`
	} `json:"checks"`
	Definition string `json:"definition"`
}

func printSchemaTable(d cliSchemaTable) {
	fmt.Printf("%s.%s (%s, %s rows, %s)\n", d.Schema, d.Name, d.Kind, schemaRows(d.Rows), schemaSize(d.Bytes))
	if d.Comment != "" {
		fmt.Println(d.Comment)
	}
	fmt.Println()
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "COLUMN\tTYPE\tNULL\tDEFAULT\t")
	for _, c := range d.Columns {
		null, def, notes := "no", "", []string{}
		if c.Nullable {
			null = "yes"
		}
		if c.Default != nil {
			def = *c.Default
		}
		if c.Primary {
			notes = append(notes, "primary key")
		}
		if c.Extra != "" {
			notes = append(notes, c.Extra)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", c.Name, c.Type, null, def, strings.Join(notes, ", "))
	}
	tw.Flush()
	if len(d.Indexes) > 0 {
		fmt.Println("\nIndexes:")
		for _, i := range d.Indexes {
			kind := ""
			switch {
			case i.Primary:
				kind = " primary key"
			case i.Unique:
				kind = " unique"
			}
			where := ""
			if i.Where != "" {
				where = " where " + i.Where
			}
			fmt.Printf("  %s%s %s (%s)%s\n", i.Name, kind, strings.ToLower(i.Method), strings.Join(i.Columns, ", "), where)
		}
	}
	if len(d.ForeignKeys) > 0 {
		fmt.Println("\nForeign keys:")
		for _, f := range d.ForeignKeys {
			fmt.Printf("  %s (%s) -> %s.%s (%s) on delete %s\n", f.Name, strings.Join(f.Columns, ", "), f.RefSchema, f.RefTable,
				strings.Join(f.RefColumns, ", "), strings.ToLower(f.OnDelete))
		}
	}
	if len(d.ReferencedBy) > 0 {
		fmt.Println("\nReferenced by:")
		for _, f := range d.ReferencedBy {
			fmt.Printf("  %s.%s (%s) via %s\n", f.Schema, f.Table, strings.Join(f.Columns, ", "), f.Name)
		}
	}
	if len(d.Checks) > 0 {
		fmt.Println("\nChecks:")
		for _, c := range d.Checks {
			fmt.Printf("  %s %s\n", c.Name, c.Definition)
		}
	}
	if d.Definition != "" {
		fmt.Println("\nDefinition:")
		fmt.Println(strings.TrimSpace(d.Definition))
	}
}

func schemaRows(n int64) string {
	if n < 0 {
		return "?"
	}
	return fmt.Sprintf("~%d", n)
}

func schemaSize(b int64) string {
	switch {
	case b <= 0:
		return "-"
	case b < 1<<10:
		return fmt.Sprintf("%d B", b)
	case b < 1<<20:
		return fmt.Sprintf("%.1f KiB", float64(b)/(1<<10))
	case b < 1<<30:
		return fmt.Sprintf("%.1f MiB", float64(b)/(1<<20))
	}
	return fmt.Sprintf("%.1f GiB", float64(b)/(1<<30))
}
