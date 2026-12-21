package server

import (
	"strings"
	"testing"
)

// A sample of `mysql -N -B -e "$(myInsightsSQL ...)"` (tabs between
// fields, \t \n \\ escaped by the client).
const myInsightsSample = `@@flotila-insights@@ server
8.4.3	1	YES	1766300000.000000
@@flotila-insights@@ slowest
abc123	SELECT * FROM ` + "`orders`" + ` WHERE ` + "`note`" + ` = ? AND x = '\\t'	3	30.500	10.167	12	3000	0	1766303600.123456
@@flotila-insights@@ frequent
def456	SELECT ? + ?	50	1.000	0.020	50	0	1	1766303700.000000
abc123	SELECT * FROM ` + "`orders`" + ` WHERE ` + "`note`" + ` = ? AND x = '\\t'	3	30.500	10.167	12	3000	0	1766303600.123456
@@flotila-insights@@ heaviest
abc123	SELECT * FROM ` + "`orders`" + ` WHERE ` + "`note`" + ` = ? AND x = '\\t'	3	30.500	10.167	12	3000	0	1766303600.123456
@@flotila-insights@@ tables
orders	InnoDB	1200	163840	81920
notes	MyISAM	0	0	1024
@@flotila-insights@@ indexes
orders	PRIMARY	0	BTREE	1	id
orders	by_customer	1	BTREE	1	customer_id
orders	by_customer_date	1	BTREE	1	customer_id
orders	by_customer_date	1	BTREE	2	created_at
orders	dup_a	1	BTREE	1	sku
orders	dup_b	1	BTREE	1	sku
orders	uniq_sku	0	BTREE	1	sku
orders	ft	1	FULLTEXT	1	note
orders	expr	1	BTREE	1	
orders	pfx	1	BTREE	1	note(10)
@@flotila-insights@@ usage
orders	PRIMARY	40
orders	by_customer	0
orders	by_customer_date	7
orders	dup_a	0
orders	uniq_sku	0
orders	pfx	0
@@flotila-insights@@ connections
12	app	10.0.0.5:51234	shop	Query	3	executing	SELECT SLEEP(10)\nFROM dual
13	app	10.0.0.5:51236	shop	Sleep	120		
`

func TestParseMyInsights(t *testing.T) {
	v, err := parseMyInsights(myInsightsSample)
	if err != nil {
		t.Fatal(err)
	}
	d := v.Data
	if !v.PerformanceSchema || !v.Statements || d.Version != "8.4.3" || d.StatsSince == nil || d.StatsSince.Unix() != 1766300000 {
		t.Fatalf("%+v", v)
	}
	if len(d.Slowest) != 1 || len(d.Frequent) != 2 || len(d.Heaviest) != 1 {
		t.Fatalf("statements %d %d %d", len(d.Slowest), len(d.Frequent), len(d.Heaviest))
	}
	s := d.Slowest[0]
	if s.ID != "abc123" || !strings.HasSuffix(s.Query, `x = '\t'`) || s.Calls != 3 || s.TotalMS != 30.5 || s.MeanMS != 10.167 ||
		s.Rows != 12 || s.RowsExamined != 3000 || s.LastSeen == nil || s.LastSeen.Unix() != 1766303600 {
		t.Fatalf("%+v", s)
	}
	if d.Frequent[0].Errors != 1 {
		t.Fatalf("%+v", d.Frequent[0])
	}
	if len(d.Tables) != 2 || d.Tables[0].Engine != "InnoDB" || d.Tables[0].Rows != 1200 || d.Tables[0].TotalBytes != 245760 {
		t.Fatalf("%+v", d.Tables)
	}
	// Unused: seen with no use, not unique, not the primary key.
	var unused []string
	for _, i := range d.Unused {
		unused = append(unused, i.Name)
	}
	if strings.Join(unused, ",") != "by_customer,dup_a,pfx" {
		t.Fatalf("unused %v", unused)
	}
	// Redundant: a prefix of a longer one, and of two alike the later
	// name and the non-unique one next to a unique index.
	got := map[string]string{}
	for _, r := range d.Redundant {
		got[r.Name] = r.By
	}
	if len(got) != 3 || got["by_customer"] != "by_customer_date" || got["dup_a"] != "uniq_sku" || got["dup_b"] != "dup_a" && got["dup_b"] != "uniq_sku" {
		t.Fatalf("redundant %v", got)
	}
	for _, r := range d.Redundant {
		if r.Name == "by_customer" && r.Drop != "ALTER TABLE `orders` DROP INDEX `by_customer`" {
			t.Fatal(r.Drop)
		}
	}
	if len(d.Connections) != 2 {
		t.Fatalf("%+v", d.Connections)
	}
	c := d.Connections[0]
	if c.ID != 12 || c.User != "app" || c.Command != "Query" || c.TimeS != 3 || c.State != "executing" || c.Query != "SELECT SLEEP(10)\nFROM dual" {
		t.Fatalf("%+v", c)
	}
	if d.Connections[1].Query != "" || d.Connections[1].Command != "Sleep" {
		t.Fatalf("%+v", d.Connections[1])
	}
}

func TestParseMyInsightsNoPerformanceSchema(t *testing.T) {
	out := "@@flotila-insights@@ server\n11.4.4-MariaDB\t0\tNO\t0\n@@flotila-insights@@ slowest\n@@flotila-insights@@ tables\nt\tInnoDB\t1\t16384\t0\n" +
		"@@flotila-insights@@ indexes\n@@flotila-insights@@ usage\n@@flotila-insights@@ connections\n"
	v, err := parseMyInsights(out)
	if err != nil {
		t.Fatal(err)
	}
	if v.PerformanceSchema || v.Statements || v.Data.Unused != nil || v.Data.Slowest != nil || len(v.Data.Tables) != 1 || v.Data.Connections == nil || v.Data.StatsSince != nil {
		t.Fatalf("%+v", v)
	}
	if _, err := parseMyInsights("ERROR 1045 (28000): Access denied"); err == nil {
		t.Fatal("garbage parsed")
	}
}

func TestMyInsightsSQL(t *testing.T) {
	sql := myInsightsSQL("mysql", "it's")
	if !strings.HasPrefix(sql, "SET SESSION information_schema_stats_expiry = 0;") || !strings.Contains(sql, "SCHEMA_NAME = 'it''s'") {
		t.Fatal(sql)
	}
	if strings.Contains(myInsightsSQL("mariadb", "db"), "information_schema_stats_expiry") {
		t.Fatal("mariadb has no information_schema_stats_expiry")
	}
	for _, name := range []string{"server", "slowest", "frequent", "heaviest", "tables", "indexes", "usage", "connections"} {
		if !strings.Contains(sql, "SELECT '"+myInsightsSep+name+"';") {
			t.Fatalf("no section %s", name)
		}
	}
	if myQuote(`a\'b`) != `'a\\''b'` {
		t.Fatal(myQuote(`a\'b`))
	}
}
