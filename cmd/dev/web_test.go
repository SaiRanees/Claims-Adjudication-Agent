package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const adr0021 = "../../docs/adr/0021-web-app-built-in-a-pinned-node-container.md"

// TestWebVersionsMatchTheADR: every package in ADR 0021's table is in web/package.json at
// exactly the table's version, in dependencies or devDependencies as the table says, the lock
// file installs that version, and package.json has nothing the table doesn't list.
func TestWebVersionsMatchTheADR(t *testing.T) {
	adr, err := os.ReadFile(adr0021)
	if err != nil {
		t.Fatal(err)
	}
	row := regexp.MustCompile("(?m)^\\| `([@a-z0-9/._-]+)`( \\(dev\\))? \\| ([0-9]+\\.[0-9]+\\.[0-9]+) \\| (20[0-9]{2}-[0-9]{2}-[0-9]{2}) \\|")
	type pin struct {
		version string
		dev     bool
	}
	table := map[string]pin{}
	for _, m := range row.FindAllStringSubmatch(string(adr), -1) {
		table[m[1]] = pin{version: m[3], dev: m[2] != ""}
	}
	if len(table) == 0 {
		t.Fatal("ADR 0021 has no package rows")
	}

	var manifest struct {
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	readJSON(t, filepath.Join("..", "..", "web", "package.json"), &manifest)
	var lock struct {
		Packages map[string]struct {
			Version         string            `json:"version"`
			Dependencies    map[string]string `json:"dependencies"`
			DevDependencies map[string]string `json:"devDependencies"`
		} `json:"packages"`
	}
	readJSON(t, filepath.Join("..", "..", "web", "package-lock.json"), &lock)
	root := lock.Packages[""]

	for name, p := range table {
		got, lockRoot := manifest.Dependencies[name], root.Dependencies[name]
		if p.dev {
			got, lockRoot = manifest.DevDependencies[name], root.DevDependencies[name]
		}
		if got != p.version {
			t.Errorf("%s: package.json has %q (dev %v), ADR 0021 pins %s", name, got, p.dev, p.version)
		}
		if lockRoot != p.version {
			t.Errorf("%s: the lock file's root asks for %q, ADR 0021 pins %s", name, lockRoot, p.version)
		}
		if v := lock.Packages["node_modules/"+name].Version; v != p.version {
			t.Errorf("%s: the lock file installs %q, ADR 0021 pins %s", name, v, p.version)
		}
	}
	for _, deps := range []map[string]string{manifest.Dependencies, manifest.DevDependencies} {
		for name := range deps {
			if _, ok := table[name]; !ok {
				t.Errorf("package.json has %s, which ADR 0021's table doesn't list", name)
			}
		}
	}
}

// TestPinnedWebImages: the images the dev tool runs are the ones ADR 0021 pins, by tag and
// digest; compose.yaml's web service runs the same Node image; and Playwright's image tag is
// the @playwright/test version in package.json.
func TestPinnedWebImages(t *testing.T) {
	adr, err := os.ReadFile(adr0021)
	if err != nil {
		t.Fatal(err)
	}
	for _, image := range []string{nodeImage, playwrightImage} {
		tag, digest, ok := strings.Cut(image, "@")
		if !ok || !strings.HasPrefix(digest, "sha256:") || len(digest) != len("sha256:")+64 {
			t.Errorf("%s isn't pinned by tag and digest", image)
			continue
		}
		if !strings.Contains(string(adr), "`"+tag+"` | `"+digest+"`") {
			t.Errorf("ADR 0021 doesn't pin %s at %s", tag, digest)
		}
	}
	compose, err := os.ReadFile(filepath.Join("..", "..", "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(compose), "image: "+nodeImage+"\n") {
		t.Errorf("compose.yaml's web service doesn't run %s", nodeImage)
	}
	var manifest struct {
		DevDependencies map[string]string `json:"devDependencies"`
	}
	readJSON(t, filepath.Join("..", "..", "web", "package.json"), &manifest)
	if want := ":v" + manifest.DevDependencies["@playwright/test"] + "-"; !strings.Contains(playwrightImage, want) {
		t.Errorf("Playwright's image %s doesn't match @playwright/test %s", playwrightImage, manifest.DevDependencies["@playwright/test"])
	}
}

// TestWebTasks: the web tasks session 4 names exist, and web-check starts from npm ci.
func TestWebTasks(t *testing.T) {
	var names []string
	for _, task := range tasks() {
		names = append(names, task.name)
	}
	for _, want := range []string{"web", "web-build", "web-gen", "web-check", "web-test", "web-cors"} {
		if !slices.Contains(names, want) {
			t.Errorf("task %s is missing", want)
		}
	}
	if !strings.HasPrefix(webCheckScript, npmCI) {
		t.Error("web-check doesn't start from npm ci")
	}
}

// TestStackTasksIncludeTheAppProfile: dev down, reset and ps pass --profile app, so the app's
// services stop (and show) with the stack, and reset still deletes the volumes.
func TestStackTasksIncludeTheAppProfile(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		want []string
	}{
		{"down", downArgs, []string{"--profile", "app", "down"}},
		{"reset", resetArgs, []string{"--profile", "app", "down", "--volumes", "--remove-orphans"}},
		{"ps", psArgs, []string{"--profile", "app", "ps"}},
	} {
		if !slices.Equal(c.args, c.want) {
			t.Errorf("dev %s runs docker compose %q, want %q", c.name, c.args, c.want)
		}
	}
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}
