package server

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestSchemaParams(t *testing.T) {
	for _, bad := range []string{`a\b`, "a\nb", "a\x00b", strings.Repeat("x", 129), "\xff"} {
		r := httptest.NewRequest("GET", "/api/addons/x/schema?"+url.Values{"q": {bad}}.Encode(), nil)
		if _, err := schemaParam(r, "q"); err == nil {
			t.Errorf("q %q accepted", bad)
		}
	}
	r := httptest.NewRequest("GET", "/x?"+url.Values{"name": {` o'neil "x" `}}.Encode(), nil)
	if v, err := schemaParam(r, "name"); err != nil || v != `o'neil "x"` {
		t.Fatalf("name %q %v", v, err)
	}
	for q, ok := range map[string]bool{"": true, "limit=1": true, "limit=1000&offset=5": true, "limit=0": false, "limit=1001": false, "offset=-1": false, "limit=x": false} {
		r := httptest.NewRequest("GET", "/x?"+q, nil)
		if _, _, err := schemaPage(r); (err == nil) != ok {
			t.Errorf("%q: %v", q, err)
		}
	}
	if l, o, _ := schemaPage(httptest.NewRequest("GET", "/x", nil)); l != 200 || o != 0 {
		t.Fatalf("defaults %d %d", l, o)
	}
}

func TestSchemaSQLQuotes(t *testing.T) {
	sql := pgSchemaOverviewSQL("my'schema", "o'neil", 50, 100)
	for _, want := range []string{`n.nspname = 'my''schema'`, `lower('o''neil')`, "LIMIT 50 OFFSET 100"} {
		if !strings.Contains(sql, want) {
			t.Errorf("overview lacks %s", want)
		}
	}
	if sql := pgSchemaOverviewSQL("", "", 1, 0); strings.Contains(sql, "strpos") || strings.Contains(sql, "n.nspname = '") {
		t.Errorf("unfiltered overview filters: %s", sql)
	}
	sql = pgSchemaTableSQL("public", "x'; DROP TABLE t; --")
	if !strings.Contains(sql, `c.relname = 'x''; DROP TABLE t; --'`) {
		t.Errorf("table literal: %s", sql)
	}
	my := mySchemaOverviewSQL("mysql", "app", "", "a'b", 10, 0)
	if !strings.Contains(my, `LOWER('a''b')`) || !strings.Contains(my, "information_schema_stats_expiry") {
		t.Errorf("mysql overview: %s", my)
	}
	if my := mySchemaOverviewSQL("mariadb", "app", "other", "", 10, 0); !strings.Contains(my, "AND FALSE") || strings.Contains(my, "stats_expiry") {
		t.Errorf("mariadb other schema: %s", my)
	}
	my = mySchemaTableSQL("mariadb", "app", "t`'x")
	if !strings.Contains(my, `TABLE_NAME = 't`+"`"+`''x'`) || !strings.Contains(my, "c.TABLE_NAME = t.TABLE_NAME") {
		t.Errorf("mariadb table: %s", my)
	}
}

func TestParseMySchema(t *testing.T) {
	sep := schemaSep
	out := sep + "counts\n3\t1\n" + sep + "total\n2\n" + sep + "tables\n" +
		"orders\tBASE TABLE\tInnoDB\t120\t49152\tthe orders\n" +
		"recent\tVIEW\t\t-1\t0\t\n"
	v, err := parseMySchemaOverview(out, "app")
	if err != nil {
		t.Fatal(err)
	}
	if v.Total != 2 || len(v.Schemas) != 1 || v.Schemas[0].Tables != 3 || v.Schemas[0].Views != 1 || len(v.Tables) != 2 {
		t.Fatalf("overview %+v", v)
	}
	if o := v.Tables[0]; o.Name != "orders" || o.Kind != "table" || o.Rows != 120 || o.Bytes != 49152 || o.Comment != "the orders" || o.Schema != "app" {
		t.Fatalf("orders %+v", o)
	}
	if r := v.Tables[1]; r.Kind != "view" || r.Rows != -1 {
		t.Fatalf("view %+v", r)
	}
	if _, err := parseMySchemaOverview("ERROR", "app"); err == nil {
		t.Fatal("garbage parsed")
	}

	det := sep + "table\nBASE TABLE\tInnoDB\t5\t16384\t\n" +
		sep + "columns\n" +
		"1\tid\tint\tNO\t1\t\tPRI\tauto_increment\t\n" +
		"2\tcustomer_id\tint\tYES\t1\tNULL\tMUL\t\t\n" +
		"3\tnote\tvarchar(20)\tYES\t0\tNULL\t\t\tfree\\ttext\n" +
		"4\tcreated\ttimestamp\tNO\t0\tCURRENT_TIMESTAMP\t\tDEFAULT_GENERATED on update CURRENT_TIMESTAMP\t\n" +
		sep + "indexes\n" +
		"\tPRIMARY\t0\tBTREE\t1\tid\n" +
		"\tby_customer\t1\tBTREE\t1\tcustomer_id\n" +
		"\tby_customer\t1\tBTREE\t2\tnote(10)\n" +
		sep + "fks\n" +
		"orders_customer\torders\tcustomer_id\tapp\tcustomers\tid\tNO ACTION\tCASCADE\n" +
		sep + "refs\n" +
		"items_order\titems\torder_id\tapp\torders\tid\tRESTRICT\tCASCADE\n" +
		"items_order\titems\tline\tapp\torders\tline\tRESTRICT\tCASCADE\n" +
		"x_order\tx\torder_id\tapp\torders\tid\tRESTRICT\tRESTRICT\n" +
		sep + "checks\npositive\t`id` > 0\n" + sep + "view\n"
	d, err := parseMySchemaTable(det, "mariadb", "app", "orders")
	if err != nil || d == nil {
		t.Fatal(d, err)
	}
	if len(d.Columns) != 4 || !d.Columns[0].Primary || d.Columns[0].Extra != "auto_increment" || d.Columns[0].Nullable {
		t.Fatalf("columns %+v", d.Columns)
	}
	if d.Columns[1].Default != nil || d.Columns[2].Default != nil || d.Columns[2].Comment != "free\ttext" {
		t.Fatalf("mariadb NULL default %+v", d.Columns[1:3])
	}
	if c := d.Columns[3]; c.Default == nil || *c.Default != "CURRENT_TIMESTAMP" || c.Extra != "on update CURRENT_TIMESTAMP" {
		t.Fatalf("created %+v", c)
	}
	if len(d.Indexes) != 2 || !d.Indexes[0].Primary || !d.Indexes[0].Unique || strings.Join(d.Indexes[1].Columns, ",") != "customer_id,note(10)" || d.Indexes[1].Unique {
		t.Fatalf("indexes %+v", d.Indexes)
	}
	if len(d.ForeignKeys) != 1 || d.ForeignKeys[0].RefTable != "customers" || d.ForeignKeys[0].OnDelete != "CASCADE" || d.ForeignKeys[0].Table != "" {
		t.Fatalf("fks %+v", d.ForeignKeys)
	}
	if len(d.ReferencedBy) != 2 || d.ReferencedBy[0].Table != "items" || strings.Join(d.ReferencedBy[0].Columns, ",") != "order_id,line" ||
		strings.Join(d.ReferencedBy[0].RefColumns, ",") != "id,line" || d.ReferencedBy[1].Table != "x" {
		t.Fatalf("refs %+v", d.ReferencedBy)
	}
	if len(d.Checks) != 1 || d.Checks[0].Definition != "`id` > 0" || d.Definition != "" {
		t.Fatalf("checks %+v", d.Checks)
	}
	// MySQL: NULL is a real NULL, the string 'NULL' a default.
	if d, _ := parseMySchemaTable(det, "mysql", "app", "orders"); d.Columns[2].Default == nil || *d.Columns[2].Default != "NULL" {
		t.Fatalf("mysql default %+v", d.Columns[2])
	}
	none := sep + "table\n" + sep + "columns\n" + sep + "indexes\n" + sep + "fks\n" + sep + "refs\n" + sep + "checks\n" + sep + "view\n"
	if d, err := parseMySchemaTable(none, "mysql", "app", "nope"); d != nil || err != nil {
		t.Fatalf("missing table %v %v", d, err)
	}
	if _, err := parseMySchemaTable("boom", "mysql", "app", "nope"); err == nil {
		t.Fatal("garbage parsed")
	}
}
