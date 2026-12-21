package server

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMatchRank(t *testing.T) {
	cases := []struct {
		q, s string
		want int
	}{
		{"shop", "shop", rankExact},
		{"shop", "Shop", rankExact},
		{"sho", "shop", rankPrefix},
		{"api", "shop-api", rankWord},
		{"example", "https://www.example.com", rankWord},
		{"op", "shop", rankSubstring},
		{"pi", "shop-api-pi", rankWord}, // a later word start beats the first substring
		{"x", "shop", 0},
		{"shop", "", 0},
		{"čaj", "zelený-čaj", rankWord},
	}
	for _, c := range cases {
		if got := matchRank(c.q, c.s); got != c.want {
			t.Errorf("matchRank(%q, %q) = %d, want %d", c.q, c.s, got, c.want)
		}
	}
	if bestRank("web", "api", "", "website") != rankPrefix {
		t.Error("bestRank: want the best key")
	}
}

func TestSearchResultsOrderAndCaps(t *testing.T) {
	ss := searchSet{}
	ss.add(0, searchResult{Type: "app", Title: "never"})
	ss.add(rankSubstring, searchResult{Type: "app", ID: "p--e--myshop", Title: "myshop"})
	ss.add(rankPrefix, searchResult{Type: "database", ID: "p--e--shopdb", Title: "shopdb"})
	ss.add(rankPrefix, searchResult{Type: "app", ID: "p--e--shopfront", Title: "shopfront"})
	ss.add(rankExact, searchResult{Type: "project", ID: "shop", Title: "shop"})
	for i := range 10 {
		ss.add(rankWord, searchResult{Type: "service", ID: fmt.Sprint("a/", i), Title: fmt.Sprint("x-shop", i)})
	}
	res, truncated := ss.results(3, 50)
	var got []string
	for _, r := range res {
		got = append(got, r.Type+":"+r.Title+":"+r.Match)
	}
	want := "project:shop:exact app:shopfront:prefix database:shopdb:prefix service:x-shop0:word service:x-shop1:word service:x-shop2:word app:myshop:substring"
	if strings.Join(got, " ") != want || !truncated {
		t.Fatalf("results %q (truncated %v)\nwant %q", got, truncated, want)
	}
	if res, truncated := ss.results(8, 2); len(res) != 2 || !truncated {
		t.Fatalf("overall limit: %d %v", len(res), truncated)
	}
	if res, truncated := (searchSet{}).results(8, 20); res == nil || len(res) != 0 || truncated {
		t.Fatalf("empty: %v %v", res, truncated)
	}
}

func TestSearchParams(t *testing.T) {
	for _, c := range []struct {
		qs    string
		q     string
		limit int
		bad   bool
	}{
		{"q=shop", "shop", searchDefaultLimit, false},
		{"q=%20a%20&limit=5", "a", 5, false},
		{"q=", "", 0, true},
		{"q=%20", "", 0, true},
		{"q=a&limit=0", "", 0, true},
		{"q=a&limit=51", "", 0, true},
		{"q=a&limit=x", "", 0, true},
		{"q=" + strings.Repeat("a", 100), strings.Repeat("a", 100), searchDefaultLimit, false},
		{"q=" + strings.Repeat("a", 101), "", 0, true},
	} {
		q, limit, err := searchParams(httptest.NewRequest("GET", "/api/search?"+c.qs, nil))
		if (err != nil) != c.bad || q != c.q || limit != c.limit {
			t.Errorf("%s: %q %d %v", c.qs, q, limit, err)
		}
	}
}

func TestIDProject(t *testing.T) {
	if p, ok := idProject("shop--prod--web"); p != "shop" || !ok {
		t.Fatal(p, ok)
	}
	if _, ok := idProject("web"); ok {
		t.Fatal("old record: project unknown")
	}
}
