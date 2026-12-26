package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// deployKey is GET/POST /api/apps/{id}/deploy-key (git over SSH, #832).
type deployKey struct {
	App         string `json:"app"`
	Repo        string `json:"repo"`
	SSH         bool   `json:"ssh"`
	User        string `json:"user"`
	Host        string `json:"host"`
	PublicKey   string `json:"public_key"`
	Fingerprint string `json:"fingerprint"`
	Created     string `json:"created"`
	Pinned      string `json:"pinned"`
	HostKeys    []struct {
		Hosts       []string `json:"hosts"`
		Type        string   `json:"type"`
		Fingerprint string   `json:"fingerprint"`
	} `json:"host_keys"`
}

// appsDeployKey: flotila apps deploy-key [-a] APP [-rotate|-pin] [-json]:
// the public key to add to the git host, and the pinned host key.
func appsDeployKey(args []string) error {
	a := newAppFlags("apps deploy-key", false)
	rotate := a.fs.Bool("rotate", false, "make a new deploy key (add it to the git host, then remove the old one there)")
	pin := a.fs.Bool("pin", false, "pin the git host's current key again (after it changed on purpose)")
	asJSON := a.fs.Bool("json", false, "print the API's answer")
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 1 {
		*a.app = pos[0]
	} else if len(pos) > 1 || (*rotate && *pin) {
		return fmt.Errorf("usage: flotila apps deploy-key [-a] APP [-rotate|-pin] [-json]")
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var v deployKey
	switch {
	case *rotate:
		err = c.doJSON("POST", appPath(id, "/deploy-key"), map[string]string{"action": "rotate"}, &v)
	case *pin:
		err = c.doJSON("POST", appPath(id, "/deploy-key"), map[string]string{"action": "pin"}, &v)
	default:
		err = c.getJSON(appPath(id, "/deploy-key"), &v)
	}
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(v)
	}
	printDeployKey(v)
	return nil
}

func printDeployKey(v deployKey) {
	if !v.SSH {
		fmt.Printf("%s: the repository is not an SSH address (git@host:org/repo.git); no deploy key\n", v.App)
		return
	}
	if v.PublicKey == "" {
		fmt.Printf("%s: no deploy key yet (save the app)\n", v.App)
	} else {
		fmt.Printf("Deploy key of %s (%s, created %s):\n\n%s\n\n", v.App, v.Fingerprint, v.Created, v.PublicKey)
		fmt.Println("Add it to the repository with read access: GitHub/Gitea/Forgejo: Settings → Deploy keys;")
		fmt.Println("GitLab: Settings → Repository → Deploy keys; Bitbucket: Repository settings → Access keys;")
		fmt.Println("Azure DevOps: User settings → SSH public keys; plain git: the git user's authorized_keys.")
	}
	fmt.Println()
	switch v.Pinned {
	case "":
		fmt.Printf("Host key of %s: not pinned yet; the next build pins the key it sees (or: flotila apps deploy-key -pin)\n", v.Host)
	default:
		how := "pinned at the first fetch"
		if v.Pinned == "given" {
			how = "from source.known_hosts"
		}
		fmt.Printf("Host key of %s (%s):\n", v.Host, how)
		for _, k := range v.HostKeys {
			fmt.Printf("  %s %s (%s)\n", k.Type, k.Fingerprint, strings.Join(k.Hosts, ","))
		}
		fmt.Println("Compare it with the fingerprint your git host publishes.")
	}
}
