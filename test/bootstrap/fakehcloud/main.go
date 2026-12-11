// fakehcloud is a tiny stand-in for the Hetzner Cloud API, for testing
// cluster autoscaling with test/bootstrap: a "server" is a bs-style systemd
// container on the flotila-bs network that runs its user data like
// cloud-init would. It needs the docker CLI and socket (see autoscale.sh).
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/autoscale/hcloudtest"
)

type server struct {
	ID         int               `json:"id"`
	Name       string            `json:"name"`
	Status     string            `json:"status"`
	Created    time.Time         `json:"created"`
	Labels     map[string]string `json:"labels"`
	ServerType struct {
		Name string `json:"name"`
	} `json:"server_type"`
	ip string
}

var (
	mu      sync.Mutex
	servers = map[int]*server{}
	nextID  = 1
	repo    = os.Getenv("REPO") // host path of the checkout, mounted at /root/flotila
)

func docker(args ...string) (string, error) {
	out, err := exec.Command("docker", args...).CombinedOutput()
	return string(out), err
}

// boot starts the container and runs the user data in it.
func boot(s *server, userData string) {
	docker("rm", "-f", "-v", s.Name)
	out, err := docker("run", "-d", "--privileged", "--cgroupns=host", "--name", s.Name, "--hostname", s.Name,
		"--label", "flotila-bs=autoscaled", "--network", "flotila-bs", "--ip", s.ip,
		"--tmpfs", "/run", "--tmpfs", "/run/lock", "-v", "/var/lib/docker", "-v", "/var/lib/containerd",
		"-v", repo+":/root/flotila:ro", "flotila-bs-node")
	if err != nil {
		log.Printf("%s: docker run: %v %s", s.Name, err, out)
		return
	}
	time.Sleep(3 * time.Second)
	mu.Lock()
	s.Status = "running"
	mu.Unlock()
	cmd := exec.Command("docker", "exec", "-i", s.Name, "sh", "-c", "cat >/root/user-data && sh /root/user-data >/var/log/user-data.log 2>&1")
	cmd.Stdin = strings.NewReader(userData)
	if out, err := cmd.CombinedOutput(); err != nil {
		log.Printf("%s: user data failed: %v %s (docker exec %s cat /var/log/user-data.log)", s.Name, err, out, s.Name)
		return
	}
	log.Printf("%s: user data done", s.Name)
}

// edgeMode fakes servers with public addresses, load balancers and
// floating IPs instead (the edge entry): EDGE_SERVERS="1=bs1=10.88.0.11 …",
// floating IP 7 (198.51.100.77), load balancers made in a network get
// EDGE_LB_PRIVATE_IP; GET /state shows them.
func edgeMode(spec string) {
	e := hcloudtest.NewEdge()
	e.PrivateIP = os.Getenv("EDGE_LB_PRIVATE_IP")
	for _, f := range strings.Fields(spec) {
		var id int64
		parts := strings.Split(f, "=")
		if len(parts) != 3 {
			log.Fatalf("EDGE_SERVERS: %q is not id=name=ip", f)
		}
		fmt.Sscan(parts[0], &id)
		e.AddServer(id, parts[1], parts[2])
	}
	e.AddFloatingIP(7, "198.51.100.77")
	http.HandleFunc("/v1/", func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/v1")
		if !hcloudtest.Serve(w, r, p) && !e.Serve(w, r, p) {
			http.NotFound(w, r)
			return
		}
		log.Printf("%s %s", r.Method, r.URL.Path)
	})
	http.HandleFunc("GET /state", func(w http.ResponseWriter, r *http.Request) { json.NewEncoder(w).Encode(e.State()) })
	log.Fatal(http.ListenAndServe(":8080", nil))
}

func main() {
	if spec := os.Getenv("EDGE_SERVERS"); spec != "" {
		edgeMode(spec)
	}
	// Locations, server types, images, network 1, firewall 10, SSH key "ops".
	for _, list := range []string{"locations", "server_types", "images", "networks", "firewalls", "ssh_keys"} {
		http.HandleFunc("GET /v1/"+list, func(w http.ResponseWriter, r *http.Request) { hcloudtest.Serve(w, r, list) })
	}
	http.HandleFunc("/v1/servers", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case "GET":
			k, v, _ := strings.Cut(r.URL.Query().Get("label_selector"), "=")
			list := []*server{}
			for _, s := range servers {
				if k == "" || s.Labels[k] == v {
					list = append(list, s)
				}
			}
			json.NewEncoder(w).Encode(map[string]any{"servers": list, "meta": map[string]any{"pagination": map[string]any{"next_page": nil}}})
		case "POST":
			var b struct {
				Name       string            `json:"name"`
				ServerType string            `json:"server_type"`
				UserData   string            `json:"user_data"`
				Labels     map[string]string `json:"labels"`
			}
			if err := json.NewDecoder(r.Body).Decode(&b); err != nil || b.Name == "" {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":{"code":"invalid_input","message":"bad body"}}`)
				return
			}
			s := &server{ID: nextID, Name: b.Name, Status: "initializing", Created: time.Now().UTC(), Labels: b.Labels,
				ip: fmt.Sprintf("10.88.0.%d", 100+nextID)}
			s.ServerType.Name = b.ServerType
			nextID++
			servers[s.ID] = s
			log.Printf("create %s (%s) at %s", s.Name, b.ServerType, s.ip)
			go boot(s, b.UserData)
			json.NewEncoder(w).Encode(map[string]any{"server": s})
		}
	})
	http.HandleFunc("DELETE /v1/servers/{id}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		for id, s := range servers {
			if fmt.Sprint(id) == r.PathValue("id") {
				log.Printf("delete %s", s.Name)
				docker("rm", "-f", "-v", s.Name)
				delete(servers, id)
				json.NewEncoder(w).Encode(map[string]any{"action": map[string]any{"status": "running"}})
				return
			}
		}
		w.WriteHeader(404)
		fmt.Fprint(w, `{"error":{"code":"not_found","message":"server not found"}}`)
	})
	log.Fatal(http.ListenAndServe(":8080", nil))
}
