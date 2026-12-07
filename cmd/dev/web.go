package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// The web page (ADR 0021). Node runs only in these pinned images, never on the host; their
// tags and digests are in ADR 0021's table, and compose.yaml's web service uses nodeImage
// (TestPinnedWebImages holds all three to each other).
const (
	nodeImage       = "node:26.13.1-alpine@sha256:6bd9ab43c0ec0190ca7b2d193906cb8b7edf6e7f4afa43ddeccd6452710bffb5"
	playwrightImage = "mcr.microsoft.com/playwright:v1.65.1-noble@sha256:1507cbfc550a63a6b7396791ca4f00df17beb56342d2447b3f106c306f525579"
	// webOrigin is the Vite dev server's origin, which the bucket's CORS lets PUT an upload.
	webOrigin = "http://localhost:5173"
	// webModules holds web/node_modules for the dev tool's Node runs: a volume, never the host.
	webModules = "claims-agent-web-node-modules"
)

// The subjects web-test and the demo mint their tokens for. None may start with the test
// principals' prefix: `dev app` runs with SKIP_TEST_CLAIMS on, which would leave their claims'
// workflows unstarted (ADR 0026; TestTheDevSubjectsAreNotTestPrincipals).
const (
	webTestSubject     = "web-test"
	webReviewerSubject = "web-test-reviewer"
	demoSubject        = "demo"
)

// The scripts the Node tasks run in web/, in nodeImage. Each starts from `npm ci`, which
// installs exactly web/package-lock.json into an emptied node_modules.
const (
	npmCI = "npm ci --no-audit --no-fund"
	// webCheckScript regenerates the types into a scratch file and fails if they differ from
	// the committed ones, then type-checks and builds into a scratch directory.
	webCheckScript = npmCI + `
npx openapi-typescript ../api/openapi.yaml --output /tmp/schema.ts
if ! cmp -s /tmp/schema.ts src/api/schema.ts; then
  diff -u src/api/schema.ts /tmp/schema.ts | head -40
  echo "web/src/api/schema.ts doesn't match api/openapi.yaml: run go run ./cmd/dev web-gen" >&2
  exit 1
fi
npx tsc --noEmit
npx vite build --outDir /tmp/dist --emptyOutDir
echo "web-check: the types match the contract, and the page type-checks and builds"`
)

// inNode returns a task that runs script with sh in web/ in the pinned Node image, with the
// repository bind-mounted and node_modules in its volume.
func inNode(script string) runFunc {
	return func(ctx context.Context, _ []string) error {
		root, err := os.Getwd()
		if err != nil {
			return err
		}
		return run(ctx, nil, "docker", "run", "--rm",
			"--mount", "type=bind,source="+root+",target=/src",
			"--mount", "type=volume,source="+webModules+",target=/src/web/node_modules",
			"--workdir", "/src/web",
			"--env", "npm_config_update_notifier=false",
			nodeImage, "sh", "-ec", script)
	}
}

// web sets the bucket's CORS for the page and starts the web service (npm ci, then Vite).
func web(ctx context.Context, _ []string) error {
	if err := bucketCORS(ctx, nil); err != nil {
		return err
	}
	if err := composeIn(ctx, nil, "--profile", "app", "up", "--detach", "web"); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "web: %s once npm ci has finished (go run ./cmd/dev logs web)\n", webOrigin)
	return nil
}

// app builds and starts the api, relay, worker and web containers, then lets the page's
// origin upload to the bucket.
func app(ctx context.Context, _ []string) error {
	if err := composeIn(ctx, nil, "--profile", "app", "up", "--build", "--detach"); err != nil {
		return err
	}
	return bucketCORS(ctx, nil)
}

// webTest runs the page's browser test (TestThePageTakesAPacketToReview) against `dev app`. The
// worker is started without the model key first, so it never polls the model queue: the test
// serves that queue itself from the committed cassettes, and no live model call can be made.
// The worker runs the single call, whatever .env says: the test compares the review's versions
// with the eval's single-call figures, as the review acceptance test does.
func webTest(ctx context.Context, _ []string) error {
	// Compose reads a variable from this process before .env, so an empty key here starts the
	// worker without one. The key itself is never read or printed.
	if err := os.Setenv(modelKeyVar, ""); err != nil {
		return err
	}
	if err := os.Setenv("AGENT_MODE", "single"); err != nil {
		return err
	}
	// The packet claims over ₹1 lakh with no KYC form, so the claim is asked for one and waits
	// (ADR 0025): the test adds the file through the page, and the wait is long enough that the
	// deadline never comes first.
	if err := os.Setenv("DOCUMENTS_WAIT", "30m"); err != nil {
		return err
	}
	started := time.Now()
	// The app's services and what they depend on, which starts otel-lgtm too. On an 8 GB machine
	// the stack, Vite and Chromium together don't fit beside it, so the test stops it again: that
	// frees about 600 MB, and the services' trace export just fails until `dev up` brings it back.
	if err := composeIn(ctx, nil, "--profile", "app", "up", "--build", "--detach", "api", "relay", "worker", "web"); err != nil {
		return err
	}
	if err := composeIn(ctx, nil, "stop", "otel-lgtm"); err != nil {
		return err
	}
	if err := bucketCORS(ctx, nil); err != nil {
		return err
	}
	if err := composeIn(ctx, nil, "--profile", "app", "up", "--detach", "--force-recreate", "--no-deps", "worker"); err != nil {
		return err
	}
	if err := awaitKeylessWorker(ctx, started); err != nil {
		return err
	}
	if err := awaitHTTP(ctx, webOrigin, 10*time.Minute); err != nil {
		return fmt.Errorf("the web page: %w (go run ./cmd/dev logs web)", err)
	}
	env, err := readEnvFile(".env")
	if err != nil {
		return err
	}
	for name, v := range localTestEnv(env, func(string) bool { return false }) {
		if err := os.Setenv(name, v); err != nil {
			return err
		}
	}
	// The submitter and the reviewer are different people: nobody reviews a claim they created.
	var tok, reviewer strings.Builder
	if err := mintToken(".env", []string{"submitter", webTestSubject}, &tok, time.Now); err != nil {
		return err
	}
	if err := mintToken(".env", []string{"reviewer", webReviewerSubject}, &reviewer, time.Now); err != nil {
		return err
	}
	for name, v := range map[string]string{
		"TEST_WEB_E2E": "1", "TEST_WEB_TOKEN": strings.TrimSpace(tok.String()),
		"TEST_WEB_REVIEWER_TOKEN": strings.TrimSpace(reviewer.String()), "TEST_PLAYWRIGHT_IMAGE": playwrightImage,
	} {
		if err := os.Setenv(name, v); err != nil {
			return err
		}
	}
	return run(ctx, nil, "go", "test", "-count=1", "-timeout=45m", "-v", "-run", "^TestThePageTakesAPacketToReview$", "./internal/api")
}

// keylessWorker is the line the worker logs when it starts without a model key.
const keylessWorker = "GEMINI_API_KEY isn't set"

// awaitKeylessWorker waits for the worker started after since to log that it has no model key.
func awaitKeylessWorker(ctx context.Context, since time.Time) error {
	// A recreated worker can take three minutes to reach Temporal on a machine short of memory.
	deadline := time.Now().Add(5 * time.Minute)
	for time.Now().Before(deadline) {
		//nolint:gosec // G204: a fixed docker command; the only variable is a formatted timestamp.
		out, err := exec.CommandContext(ctx, "docker", "compose", "--profile", "app", "logs", "--since", since.UTC().Format(time.RFC3339), "worker").CombinedOutput()
		if err == nil && strings.Contains(string(out), keylessWorker) {
			fmt.Fprintln(os.Stderr, "web-test: the worker has no model key and doesn't poll the model queue")
			return nil
		}
		time.Sleep(2 * time.Second)
	}
	return errors.New("the worker didn't log that it has no model key, so it might call the model; not running the browser test")
}

// awaitHTTP waits until url answers 200.
func awaitHTTP(ctx context.Context, url string, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s didn't answer 200 within %s", url, limit)
		}
		time.Sleep(2 * time.Second)
	}
}

// bucketCORS lets the page's origin PUT presigned uploads to the bucket: a
// browser's PUT carries Content-Type, which the upload's signature covers, so
// it is preflighted. It sets the rule through SeaweedFS's S3 API (PutBucketCors)
// and reads it back. Safe to re-run; `web` runs it, so it survives `dev reset`.
func bucketCORS(ctx context.Context, _ []string) error {
	env, err := readEnvFile(".env")
	if err != nil {
		return err
	}
	bucket, key, secret := env["S3_BUCKET"], env["S3_ACCESS_KEY"], env["S3_SECRET_KEY"]
	if bucket == "" || key == "" || secret == "" {
		return errors.New("S3_BUCKET, S3_ACCESS_KEY and S3_SECRET_KEY must be set in .env")
	}
	client := s3.New(s3.Options{
		Region: "us-east-1",
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: key, SecretAccessKey: secret, Source: ".env"}, nil
		}),
		BaseEndpoint: aws.String("http://" + localS3),
		UsePathStyle: true,
	})
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	rule := types.CORSRule{
		AllowedOrigins: []string{webOrigin},
		AllowedMethods: []string{"PUT"},
		AllowedHeaders: []string{"content-type"},
		ExposeHeaders:  []string{"ETag"},
		MaxAgeSeconds:  aws.Int32(300),
	}
	if _, err := client.PutBucketCors(ctx, &s3.PutBucketCorsInput{
		Bucket:            aws.String(bucket),
		CORSConfiguration: &types.CORSConfiguration{CORSRules: []types.CORSRule{rule}},
	}); err != nil {
		return fmt.Errorf("setting bucket %s's CORS: %w", bucket, err)
	}
	got, err := client.GetBucketCors(ctx, &s3.GetBucketCorsInput{Bucket: aws.String(bucket)})
	if err != nil {
		return fmt.Errorf("reading bucket %s's CORS back: %w", bucket, err)
	}
	if len(got.CORSRules) != 1 || !slices.Equal(got.CORSRules[0].AllowedOrigins, rule.AllowedOrigins) ||
		!slices.Equal(got.CORSRules[0].AllowedMethods, rule.AllowedMethods) {
		return fmt.Errorf("bucket %s's CORS reads back as %+v", bucket, got.CORSRules)
	}
	fmt.Fprintf(os.Stdout, "bucket %s: %s may PUT uploads\n", bucket, webOrigin)
	return nil
}

// demo is week 5's demo (session 7): TestTheDemo drives seeded-medical-09 through the page to
// in_review in Playwright's pinned image with video on, into out/demo/. The worker runs live in
// compose.yaml's agent mode, so the run spends the day's model quota (about 25 requests) and
// leaves no cassette. With -replay the worker is started keyless and the test serves the model
// queue from the committed cassettes: a rehearsal with no live call. The token is minted here
// and passed through the environment only; nothing prints it.
func demo(ctx context.Context, args []string) error {
	replay := false
	switch {
	case len(args) == 1 && args[0] == "-replay":
		replay = true
	case len(args) > 0:
		return fmt.Errorf("demo takes only -replay, not %q", strings.Join(args, " "))
	}
	env, err := readEnvFile(".env")
	if err != nil {
		return err
	}
	if !replay && env[modelKeyVar] == "" {
		return fmt.Errorf("%s isn't set in .env, so the worker can't run live; use -replay to rehearse", modelKeyVar)
	}
	if replay {
		// As web-test: an empty key here starts the worker without one. The key is never read or printed.
		if err := os.Setenv(modelKeyVar, ""); err != nil {
			return err
		}
	}
	started := time.Now()
	if err := composeIn(ctx, nil, "--profile", "app", "up", "--build", "--detach", "api", "relay", "worker", "web"); err != nil {
		return err
	}
	if err := bucketCORS(ctx, nil); err != nil {
		return err
	}
	// Recreated either way, so a worker left keyless by web-test gets the key back from .env.
	if err := composeIn(ctx, nil, "--profile", "app", "up", "--detach", "--force-recreate", "--no-deps", "worker"); err != nil {
		return err
	}
	if replay {
		if err := awaitKeylessWorker(ctx, started); err != nil {
			return err
		}
	} else if err := awaitWorkerLog(ctx, started, liveWorker); err != nil {
		return err
	}
	if err := awaitHTTP(ctx, webOrigin, 10*time.Minute); err != nil {
		return fmt.Errorf("the web page: %w (go run ./cmd/dev logs web)", err)
	}
	for name, v := range localTestEnv(env, func(string) bool { return false }) {
		if err := os.Setenv(name, v); err != nil {
			return err
		}
	}
	var tok strings.Builder
	if err := mintToken(".env", []string{"submitter", demoSubject}, &tok, time.Now); err != nil {
		return err
	}
	vars := map[string]string{"TEST_WEB_DEMO": "1", "TEST_WEB_TOKEN": strings.TrimSpace(tok.String()), "TEST_PLAYWRIGHT_IMAGE": playwrightImage}
	if replay {
		vars["TEST_DEMO_REPLAY"] = "1"
	}
	for name, v := range vars {
		if err := os.Setenv(name, v); err != nil {
			return err
		}
	}
	return run(ctx, nil, "go", "test", "-count=1", "-timeout=45m", "-v", "-run", "^TestTheDemo$", "./internal/api")
}

// liveWorker is the line the worker logs when it polls the model queue with a key.
const liveWorker = "model worker running"

// awaitWorkerLog waits for the worker started after since to log line.
func awaitWorkerLog(ctx context.Context, since time.Time, line string) error {
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		//nolint:gosec // G204: a fixed docker command; the only variable is a formatted timestamp.
		out, err := exec.CommandContext(ctx, "docker", "compose", "--profile", "app", "logs", "--since", since.UTC().Format(time.RFC3339), "worker").CombinedOutput()
		if err == nil && strings.Contains(string(out), line) {
			fmt.Fprintln(os.Stderr, "demo: the worker polls the model queue live")
			return nil
		}
		time.Sleep(2 * time.Second)
	}
	return fmt.Errorf("the worker didn't log %q, so it isn't polling the model queue", line)
}
