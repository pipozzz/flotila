package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestQdrantInsights(t *testing.T) {
	answers := map[string]string{
		"/":            `{"title":"qdrant - vector search engine","version":"1.21.0","commit":"abc"}`,
		"/collections": `{"result":{"collections":[{"name":"small"},{"name":"docs"}]},"status":"ok","time":0.1}`,
		"/aliases":     `{"result":{"aliases":[{"alias_name":"current","collection_name":"docs"}]},"status":"ok","time":0.1}`,
		"/telemetry": `{"result":{"collections":{"number_of_collections":2,"collections":[{"id":"docs","shards":[{"id":0,"local":{"segments":[
{"info":{"num_points":10,"ram_usage_bytes":100,"disk_usage_bytes":1000}},{"info":{"ram_usage_bytes":50,"disk_usage_bytes":500}}]}},{"id":1,"remote":[]}]},{"id":"small","shards":[]}]}},"status":"ok"}`,
		"/collections/docs": `{"result":{"status":"green","optimizer_status":"ok","points_count":20,"indexed_vectors_count":0,"segments_count":2,
"config":{"params":{"vectors":{"text":{"size":384,"distance":"Cosine"},"image":{"size":512,"distance":"Dot","on_disk":true}}}}},"status":"ok"}`,
		"/collections/small": `{"result":{"status":"yellow","optimizer_status":{"error":"disk full"},"points_count":3,"indexed_vectors_count":3,"segments_count":1,
"config":{"params":{"vectors":{"size":4,"distance":"Euclid"}}}},"status":"ok"}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("api-key") != "k" {
			http.Error(w, "Must provide an API key", 401)
			return
		}
		if r.URL.Path == "/telemetry" && r.URL.Query().Get("details_level") == "" {
			t.Errorf("telemetry without details_level")
		}
		a, ok := answers[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(a))
	}))
	defer srv.Close()

	d, err := qdrantInsights(context.Background(), qdrantClient{base: srv.URL, key: "k", hc: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if d.Version != "1.21.0" || d.CollectionCount != 2 || d.Truncated || !d.Sizes || len(d.Collections) != 2 {
		t.Fatalf("insights %+v", d)
	}
	docs, small := d.Collections[0], d.Collections[1] // most points first
	if docs.Name != "docs" || docs.Points != 20 || docs.DiskBytes != 1500 || docs.RAMBytes != 150 || docs.Optimizer != "ok" ||
		len(docs.Aliases) != 1 || docs.Aliases[0] != "current" || len(docs.Vectors) != 2 ||
		docs.Vectors[0] != (qdrantVector{Name: "image", Size: 512, Distance: "Dot", OnDisk: true}) || docs.Vectors[1].Name != "text" {
		t.Fatalf("docs %+v", docs)
	}
	if small.Status != "yellow" || small.Optimizer != "error: disk full" || len(small.Vectors) != 1 ||
		small.Vectors[0] != (qdrantVector{Size: 4, Distance: "Euclid"}) || small.DiskBytes != 0 {
		t.Fatalf("small %+v", small)
	}

	if _, err := qdrantInsights(context.Background(), qdrantClient{base: srv.URL, key: "wrong", hc: srv.Client()}); err == nil {
		t.Fatal("a wrong key must fail")
	}

	c := credentialsOf(&app.Database{Kind: "qdrant", Name: "vectors"}, "pw", "10.0.0.1:26333")
	if c["url"] != "http://10.0.0.1:26333" || c["api_key"] != "pw" || c["password"] != "" {
		t.Fatalf("credentials %v", c)
	}
}
