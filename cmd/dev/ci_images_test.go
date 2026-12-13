package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestCIImagesMatchCompose: the images CI runs its stack tests against are the ones compose.yaml
// runs on a developer's machine, tag for tag. They drifted once (Temporal 1.10.0 and SeaweedFS
// 4.53 in CI against 1.10.1 and 4.55 in compose), so a database or workflow test could pass in
// one place and not the other. A Dependabot bump of one file now fails until the other follows.
func TestCIImagesMatchCompose(t *testing.T) {
	read := func(path ...string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(append([]string{"..", ".."}, path...)...))
		if err != nil {
			t.Fatal(err)
		}
		return toLF(string(b))
	}
	// An image reference, in a compose service's `image:` or a CI service's, or in CI's
	// top-level `*_IMAGE:` variables. A line such as `image: claims-agent/api:dev` names a
	// service compose builds, which CI doesn't pull, so only the named repositories count.
	ref := regexp.MustCompile(`(?m)^\s+(?:image|[A-Z_]+_IMAGE):\s+(\S+)\s*$`)
	tags := func(src string) map[string]string {
		out := map[string]string{}
		for _, m := range ref.FindAllStringSubmatch(src, -1) {
			if i := strings.LastIndex(m[1], ":"); i > 0 {
				out[m[1][:i]] = m[1][i+1:]
			}
		}
		return out
	}
	compose, ci := tags(read("compose.yaml")), tags(read(".github", "workflows", "ci.yml"))
	for _, repo := range []string{"postgres", "temporalio/temporal", "chrislusf/seaweedfs", "migrate/migrate"} {
		switch c, k := compose[repo], ci[repo]; {
		case c == "":
			t.Errorf("compose.yaml has no %s image", repo)
		case k == "":
			t.Errorf("ci.yml has no %s image", repo)
		case c != k:
			t.Errorf("%s: compose.yaml runs %s, ci.yml %s; move them together", repo, c, k)
		}
	}
}
