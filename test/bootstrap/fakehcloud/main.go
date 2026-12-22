// fakehcloud is a tiny stand-in for the Hetzner Cloud API (/v1) and the
// DigitalOcean API (/v2, internal/autoscale/dotest), for testing cluster
// autoscaling with test/bootstrap: a server or droplet is a bs-style
// systemd container on the flotila-bs network that runs its user data like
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

	"github.com/pipozzz/flotila/internal/autoscale/dotest"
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

// boot starts the container and runs the user data in it; running is
// called once the container is up.
func boot(name, ip, userData string, running func()) {
	docker("rm", "-f", "-v", name)
	out, err := docker("run", "-d", "--privileged", "--cgroupns=host", "--name", name, "--hostname", name,
		"--label", "flotila-bs=autoscaled", "--network", "flotila-bs", "--ip", ip,
		"--tmpfs", "/run", "--tmpfs", "/run/lock", "-v", "/var/lib/docker", "-v", "/var/lib/containerd",
		"-v", repo+":/root/flotila:ro", "flotila-bs-node")
	if err != nil {
		log.Printf("%s: docker run: %v %s", name, err, out)
		return
	}
	time.Sleep(3 * time.Second)
	running()
	cmd := exec.Command("docker", "exec", "-i", name, "sh", "-c", "cat >/root/user-data && sh /root/user-data >/var/log/user-data.log 2>&1")
	cmd.Stdin = strings.NewReader(userData)
	if out, err := cmd.CombinedOutput(); err != nil {
		log.Printf("%s: user data failed: %v %s (docker exec %s cat /var/log/user-data.log)", name, err, out, name)
		return
	}
	log.Printf("%s: user data done", name)
}

func main() {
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
			go boot(s.Name, s.ip, b.UserData, func() { mu.Lock(); s.Status = "running"; mu.Unlock() })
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
	// DigitalOcean: the shared fake; droplets are containers at
	// 10.88.0.150 and up (Hetzner's servers are at .101 and up).
	do := dotest.New()
	do.OnCreate = func(d dotest.Droplet) {
		log.Printf("create droplet %s (%s) at 10.88.0.%d", d.Name, d.SizeSlug, 150+d.ID)
		go boot(d.Name, fmt.Sprintf("10.88.0.%d", 150+d.ID), d.UserData, func() { do.SetStatus(d.ID, "active") })
	}
	do.OnDelete = func(d dotest.Droplet) {
		log.Printf("delete droplet %s", d.Name)
		docker("rm", "-f", "-v", d.Name)
	}
	http.Handle("/v2/", do)
	log.Fatal(http.ListenAndServe(":8080", nil))
}
