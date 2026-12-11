// fakecf is a stand-in for the Cloudflare DNS API (internal/edgedns/cftest)
// for testing edge DNS with test/bootstrap (see edgedns.sh). Zone bs.test,
// token "cf-test"; GET /records lists the A records for the test script.
package main

import (
	"encoding/json"
	"log"
	"net/http"

	"github.com/pipozzz/flotila/internal/edgedns/cftest"
)

func main() {
	cf := cftest.New("cf-test", "bs.test")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /records", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string][]string{"edge.bs.test": cf.A("edge.bs.test")})
	})
	mux.Handle("/client/v4/", logged(cf))
	log.Fatal(http.ListenAndServe(":8080", mux))
}

func logged(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			log.Printf("%s %s", r.Method, r.URL.Path)
		}
		h.ServeHTTP(w, r)
	})
}
