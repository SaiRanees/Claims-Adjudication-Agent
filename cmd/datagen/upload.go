package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
)

// defaultAPI is where `dev up` and `dev app` serve the API.
const defaultAPI = "http://localhost:8080"

// tokenEnv names the variable a bearer token is read from when -token isn't given.
const tokenEnv = "CLAIMS_API_TOKEN"

// uploadScenario renders a scenario's packet and puts it through the public API as a submitter
// would, then prints the claim's ID. It needs the stack running with the relay and the worker
// (go run ./cmd/dev app) for the file checks, and the scenario's member in the database
// (go run ./cmd/dev seed).
func uploadScenario(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("upload", flag.ContinueOnError)
	fs.SetOutput(stderr)
	specsDir := fs.String("specs", defaultSpecs, "directory of scenario specs")
	api := fs.String("api", defaultAPI, "the API's address")
	token := fs.String("token", "", "a submitter's bearer token (default: $"+tokenEnv+"; go run ./cmd/dev token submitter <subject> prints one)")
	timeout := fs.Duration("check-timeout", 10*time.Minute, "how long to wait for the file checks")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		fmt.Fprint(stderr, usage)
		return errUsage
	}
	scenario := fs.Arg(0)
	if *token == "" {
		*token = os.Getenv(tokenEnv)
	}
	if *token == "" {
		return fmt.Errorf("no bearer token: pass -token or set %s (go run ./cmd/dev token submitter <subject> prints one)", tokenEnv)
	}

	specs, err := datagen.LoadSpecs(os.DirFS(*specsDir))
	if err != nil {
		return err
	}
	var spec *datagen.Spec
	for i := range specs {
		if specs[i].ID == scenario {
			spec = &specs[i]
		}
	}
	if spec == nil {
		return fmt.Errorf("no scenario %q in %s", scenario, *specsDir)
	}
	packet, err := datagen.Render(*spec)
	if err != nil {
		return fmt.Errorf("%s: %w", scenario, err)
	}

	u := &datagen.Uploader{
		BaseURL: *api, Token: *token, HTTP: &http.Client{Timeout: 2 * time.Minute}, CheckTimeout: *timeout,
		Progress: func(e datagen.UploadEvent) {
			if e.File != "" {
				fmt.Fprintf(stderr, "%-10s %s %s\n", e.Step, e.File, e.Detail)
				return
			}
			fmt.Fprintf(stderr, "%-10s %s\n", e.Step, e.Detail)
		},
	}
	res, err := u.Upload(ctx, *spec, packet)
	if err != nil {
		if res.ClaimID != uuid.Nil {
			fmt.Fprintf(stderr, "claim %s was left as it is\n", res.ClaimID)
		}
		return err
	}
	if res.AlreadySubmitted {
		fmt.Fprintf(stderr, "the claim was already %s; nothing was sent\n", res.Status)
	}
	fmt.Fprintln(stdout, res.ClaimID)
	return nil
}
