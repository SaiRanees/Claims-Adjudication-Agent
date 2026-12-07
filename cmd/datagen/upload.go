package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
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
	withhold := fs.String("withhold", "", "document types whose files are held back, such as claim-form,kyc: the claim is then asked for them (ADR 0025)")
	add := fs.String("add", "", "with -claim, send only the files of these document types, then submit the claim again")
	claimFlag := fs.String("claim", "", "with -add, the claim awaiting documents")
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

	held, err := documentTypes(*withhold)
	if err != nil {
		return err
	}
	adding, err := documentTypes(*add)
	if err != nil {
		return err
	}
	u := &datagen.Uploader{
		BaseURL: *api, Token: *token, HTTP: &http.Client{Timeout: 2 * time.Minute}, CheckTimeout: *timeout, Withhold: held,
		Progress: func(e datagen.UploadEvent) {
			if e.File != "" {
				fmt.Fprintf(stderr, "%-10s %s %s\n", e.Step, e.File, e.Detail)
				return
			}
			fmt.Fprintf(stderr, "%-10s %s\n", e.Step, e.Detail)
		},
	}
	if len(adding) > 0 {
		id, err := uuid.Parse(*claimFlag)
		if err != nil {
			return fmt.Errorf("-add needs -claim with the claim's ID: %w", err)
		}
		files := packet.FilesOfTypes(adding...)
		if len(files) == 0 {
			return fmt.Errorf("%s has no file of only %s", scenario, *add)
		}
		res, err := u.Resubmit(ctx, id, files)
		if err != nil {
			return err
		}
		fmt.Fprintf(stderr, "the claim is now %s\n", res.Status)
		fmt.Fprintln(stdout, res.ClaimID)
		return nil
	}
	res, err := u.Upload(ctx, *spec, packet)
	if err != nil {
		if res.ClaimID != uuid.Nil {
			fmt.Fprintf(stderr, "claim %s was left as it is\n", res.ClaimID)
		}
		return err
	}
	if len(res.Withheld) > 0 {
		fmt.Fprintf(stderr, "held back: %s\n", strings.Join(res.Withheld, ", "))
	}
	if res.AlreadySubmitted {
		fmt.Fprintf(stderr, "the claim was already %s; nothing was sent\n", res.Status)
	}
	fmt.Fprintln(stdout, res.ClaimID)
	return nil
}

// documentTypes reads a comma-separated list of document types (claim-form, kyc, ...), each one
// the generator knows.
func documentTypes(list string) ([]datagen.DocumentType, error) {
	if strings.TrimSpace(list) == "" {
		return nil, nil
	}
	known := []datagen.DocumentType{
		datagen.DocHospitalBill, datagen.DocPharmacyBill, datagen.DocPaymentReceipt, datagen.DocClaimForm,
		datagen.DocPhotoID, datagen.DocDischargeSummary, datagen.DocOTNotes, datagen.DocImplantInvoice,
		datagen.DocAdmissionAdvice, datagen.DocInvestigationReport, datagen.DocPrescription,
		datagen.DocBankDetails, datagen.DocKYC, datagen.DocOther,
	}
	var out []datagen.DocumentType
	for _, s := range strings.Split(list, ",") {
		t := datagen.DocumentType(strings.TrimSpace(s))
		if !slices.Contains(known, t) {
			return nil, fmt.Errorf("%q is not a document type (one of %v)", s, known)
		}
		out = append(out, t)
	}
	return out, nil
}
