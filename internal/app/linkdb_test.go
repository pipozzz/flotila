package app

import "testing"

func TestLinkDatabase(t *testing.T) {
	for _, l := range []DBLink{
		{DB: "p--e--main", Database: "blog"},
		{DB: "p--e--main", Kind: "postgres", Name: "main", Database: "blog_2", Role: "readonly"},
		{DB: "p--e--main", Kind: "mariadb", Name: "main", Database: "user", Replica: true},
	} {
		if err := l.ValidateRole(); err != nil {
			t.Errorf("%+v: %v", l, err)
		}
	}
	for _, l := range []DBLink{
		{DB: "x", Database: "Blog"}, {DB: "x", Database: "my-blog"}, {DB: "x", Database: "2blog"}, {DB: "x", Database: `a"b`},
		{DB: "x", Database: "postgres"}, {DB: "x", Database: "pg_x"}, {DB: "x", Database: "mysql"},
		{DB: "x", Kind: "postgres", Name: "main", Database: "main"},
		{DB: "x", Kind: "redis", Database: "blog"},
		{DB: "x", Kind: "postgres", Database: "blog", Pooled: true},
	} {
		if err := l.ValidateRole(); err == nil {
			t.Errorf("%+v passed", l)
		}
	}
}
