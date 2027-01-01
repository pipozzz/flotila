package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"
)

// cliBackupRepo is GET /api/backups/repository (and /copy, without a test).
type cliBackupRepo struct {
	Configured  bool     `json:"configured"`
	Repository  string   `json:"repository"`
	AccessKeyID string   `json:"access_key_id"`
	Region      string   `json:"region"`
	Backups     int      `json:"backups"`
	Addons      []string `json:"addons"`
	Test        *struct {
		Req      string    `json:"req"`
		Status   string    `json:"status"`
		Error    string    `json:"error"`
		Finished time.Time `json:"finished"`
	} `json:"test"`
	Password string   `json:"password"` // a generated one, once
	Warnings []string `json:"warnings"`
}

// cmdBackups: flotila backups [list], set [REPOSITORY], test (admin): the
// cluster's backup repository and the second one (-copy). The password and
// the secret key come from files or the environment, never an argument.
func cmdBackups(args []string) error {
	sub := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	if sub != "list" && sub != "set" && sub != "test" {
		return errArgs
	}
	fs := flag.NewFlagSet("backups", flag.ContinueOnError)
	asJSON := jsonFlag(fs)
	copySet := fs.Bool("copy", false, "set: the second repository, for a copy at another provider")
	generateSet := fs.Bool("generate-password", false, "set: make a new repository's password; printed once")
	passwordFile := fs.String("password-file", "", "set: file with the repository's password (or FLOTILA_BACKUP_PASSWORD)")
	accessKey := fs.String("access-key", "", "set: S3 access key ID")
	secretFile := fs.String("secret-key-file", "", "set: file with the S3 secret access key (or FLOTILA_BACKUP_SECRET_KEY)")
	region := fs.String("region", "", "set: S3 region")
	initSet := fs.Bool("init", false, "set, test: create the repository when the address is empty")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 || (len(pos) == 1 && sub != "set") {
		return errArgs
	}
	if sub != "set" {
		other := ""
		fs.Visit(func(f *flag.Flag) {
			if f.Name != "json" && (f.Name != "init" || sub != "test") {
				other = f.Name
			}
		})
		if other != "" {
			return usagef("backups %s: -%s is for backups set", sub, other)
		}
	}
	copyRepo, generate, initRepo := *copySet, *generateSet, *initSet
	c, err := newClient()
	if err != nil {
		return err
	}
	const primary, second = "/api/backups/repository", "/api/backups/copy"
	switch sub {
	case "list":
		var one, two cliBackupRepo
		if err := c.getJSON(second, &two); err != nil {
			return err
		}
		if err := c.getJSON(primary, &one); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(map[string]any{"primary": one, "copy": two})
		}
		if !one.Configured {
			fmt.Println("no backup repository: nothing is backed up. Set one:")
			fmt.Println("  flotila backups set s3:https://HOST/BUCKET -access-key ID -secret-key-file FILE -generate-password -init")
			return nil
		}
		fmt.Printf("repository  %s\n", one.Repository)
		fmt.Printf("  used by   %d add-ons and apps with scheduled backups\n", one.Backups)
		if one.Test != nil {
			fmt.Printf("  test      %s\n", repoTestText(&one))
		}
		if two.Configured {
			fmt.Printf("copy        %s\n  used by   %d add-ons\n", two.Repository, len(two.Addons))
		} else {
			fmt.Println("copy        none (flotila backups set -copy: a second one at another provider)")
		}
		return nil
	case "set":
		if generate && (copyRepo || *passwordFile != "") {
			return usagef("backups set: -generate-password is for the first repository, without -password-file")
		}
		path := primary
		if copyRepo {
			path = second
		}
		var old, saved cliBackupRepo
		if err := c.getJSON(path, &old); err != nil {
			return err
		}
		// What is not given stays as it is.
		body := map[string]any{"repository": old.Repository, "access_key_id": old.AccessKeyID, "region": old.Region}
		if len(pos) == 1 {
			body["repository"] = pos[0]
		} else if !old.Configured {
			return usagef("backups set: the repository's address, e.g. s3:https://HOST/BUCKET")
		}
		if flagSet(fs, "access-key") {
			body["access_key_id"] = *accessKey
		}
		if flagSet(fs, "region") {
			body["region"] = *region
		}
		if generate {
			body["generate_password"] = true
		} else if v, err := secretFrom(*passwordFile, "FLOTILA_BACKUP_PASSWORD"); err != nil {
			return err
		} else if v != "" {
			body["password"] = v
		}
		if v, err := secretFrom(*secretFile, "FLOTILA_BACKUP_SECRET_KEY"); err != nil {
			return err
		} else if v != "" {
			body["secret_access_key"] = v
		}
		if !copyRepo {
			body["init"] = initRepo
		} else if initRepo {
			return usagef("backups set: -init is for the first repository; the copy is created by its first use")
		}
		if err := c.doJSON("PUT", path, body, &saved); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Println("saved")
		if saved.Password != "" {
			fmt.Printf("password: %s\nKeep it outside the cluster: no backup can be restored without it, and it is not shown again.\n", saved.Password)
		}
		for _, w := range saved.Warnings {
			fmt.Fprintln(os.Stderr, "warning:", w)
		}
		if copyRepo {
			return nil
		}
		if saved.Test == nil {
			return nil // nothing to test
		}
		return waitRepoTest(c, primary, saved.Test.Req)
	case "test":
		var started cliBackupRepo
		if err := c.doJSON("POST", primary+"/test", map[string]any{"init": initRepo}, &started); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		if started.Test == nil {
			return nil
		}
		return waitRepoTest(c, primary, started.Test.Req)
	}
	return errArgs
}

// secretFrom reads a secret from file, else from the environment.
func secretFrom(file, env string) (string, error) {
	if file == "" {
		return os.Getenv(env), nil
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(b))
	if v == "" {
		return "", fmt.Errorf("%s is empty", file)
	}
	return v, nil
}

func repoTestText(v *cliBackupRepo) string {
	s := v.Test.Status
	if v.Test.Error != "" {
		s += ": " + v.Test.Error
	}
	if !v.Test.Finished.IsZero() {
		s += " (" + v.Test.Finished.Local().Format("2006-01-02 15:04") + ")"
	}
	return s
}

// repoTestPoll is how often waitRepoTest asks (tests shorten it).
var repoTestPoll = 2 * time.Second

// waitRepoTest follows the test req to its end; a failed one is an error.
func waitRepoTest(c *client, path, req string) error {
	fmt.Fprintln(os.Stderr, "testing the repository...")
	for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(repoTestPoll) {
		var v cliBackupRepo
		if err := c.getJSON(path, &v); err != nil {
			return err
		}
		switch {
		case time.Now().After(deadline):
			return fmt.Errorf("the test still runs: flotila backups shows its result")
		case v.Test == nil || v.Test.Req != req: // a server a moment behind
		case v.Test.Status == "failed":
			return fmt.Errorf("the test failed: %s", v.Test.Error)
		case v.Test.Status != "running":
			fmt.Println("test:", repoTestText(&v))
			return nil
		}
	}
}
