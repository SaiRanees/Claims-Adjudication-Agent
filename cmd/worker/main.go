// Command worker runs the Temporal workers for the "claims" task queue and, with a model key,
// the "claims-model" queue. The first hosts ClaimWorkflow, the file checks (which read
// uploads from the object store, open them in PDFium's sandbox and record each verdict in
// Postgres) and the steps that prepare and group a packet's pages. The second runs the model
// calls, which classify each page, within the free tier's limits. Extraction, the agent and
// the rules engine join in later sessions.
//
// It reads its configuration from the environment (platform.LoadWorkerConfig). On SIGINT
// or SIGTERM it stops polling and gives running activities stopGrace to finish.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/worker"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm/gemini"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/pipeline"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/workflow"
)

// stopGrace is how long running activities get to finish after a stop signal.
const stopGrace = 15 * time.Second

// The model queue's activity limits. Two files classify at once, since the limiter's one
// 15-a-minute budget is shared and more would only wait. Starts are held under 15 a minute
// (0.2 a second is 12): a start isn't a model call, but nothing here should start faster
// than the free tier could answer.
const (
	modelConcurrency     = 2
	modelStartsPerSecond = 0.2
)

func main() {
	if err := run(); err != nil {
		slog.New(slog.NewJSONHandler(os.Stderr, nil)).Error("worker stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := platform.LoadWorkerConfig(os.Getenv)
	if err != nil {
		return err
	}
	log := platform.NewLogger(os.Stderr, cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	stopTelemetry, err := platform.StartTelemetry(ctx, cfg.Telemetry, log)
	if err != nil {
		return err
	}
	defer stopTelemetry()

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("configuring the database pool: %w", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("reaching the database: %w", err)
	}

	s3 := cfg.S3
	s3.PublicEndpoint = s3.Endpoint // the worker signs no upload URLs
	objects := documents.NewObjects(s3)
	if err := objects.Ping(ctx); err != nil {
		return err
	}

	pdfium, err := documents.NewPDFium(documents.DefaultPDFiumConfig)
	if err != nil {
		return err
	}
	defer func() { _ = pdfium.Close() }()

	tc, err := platform.DialTemporal(ctx, cfg.Temporal, log)
	if err != nil {
		return err
	}
	defer tc.Close()

	// The extraction requests are rebuilt from the config wherever a stored response is read,
	// which needs no key.
	models, err := llm.DefaultConfig()
	if err != nil {
		return err
	}
	store := claims.NewStore(pool)
	w := worker.New(tc, workflow.TaskQueue, worker.Options{WorkerStopTimeout: stopGrace})
	steps := &pipeline.Pipeline{Store: store, Objects: objects, PDFium: pdfium, Config: models, Log: log, AgentMode: cfg.AgentMode, DocumentsWait: cfg.DocumentsWait}
	workflow.Register(w, &workflow.Activities{Checker: documents.NewChecker(store, objects, pdfium), Steps: steps, Agent: steps})
	if err := w.Start(); err != nil {
		return fmt.Errorf("starting the worker: %w", err)
	}
	log.Info("worker running", "temporalNamespace", cfg.Temporal.Namespace, "taskQueue", workflow.TaskQueue, "agentMode", cfg.AgentMode, "documentsWait", cfg.DocumentsWait.String())

	// The model queue has a worker of its own: its activities wait on the model's limits, and
	// a long classification must not hold up the claims queue. Without a key it isn't polled.
	var mw worker.Worker
	if cfg.GeminiAPIKey == "" {
		log.Warn("GEMINI_API_KEY isn't set: the model queue isn't polled, so claims wait at classification",
			"taskQueue", workflow.ModelTaskQueue(workflow.TaskQueue))
	} else {
		classifier, extractor, err := newModelSteps(ctx, cfg, models, store, objects)
		if err != nil {
			return err
		}
		mw = worker.New(tc, workflow.ModelTaskQueue(workflow.TaskQueue), worker.Options{
			WorkerStopTimeout: stopGrace,
			// Few at a time, and starts held under the free tier's 15 requests a minute. The
			// starts are per activity, not per model call, so the limiter is what paces calls.
			MaxConcurrentActivityExecutionSize: modelConcurrency,
			TaskQueueActivitiesPerSecond:       modelStartsPerSecond,
		})
		workflow.RegisterModel(mw, &workflow.ModelActivities{Classifier: classifier, Extractor: extractor, Lines: extractor, Loop: extractor})
		if err := mw.Start(); err != nil {
			w.Stop()
			return fmt.Errorf("starting the model worker: %w", err)
		}
		log.Info("model worker running", "taskQueue", workflow.ModelTaskQueue(workflow.TaskQueue))
	}

	<-ctx.Done()
	log.Info("shutting down")
	if mw != nil {
		mw.Stop()
	}
	w.Stop()
	log.Info("stopped")
	return nil
}

// newModelSteps builds the live model client (ADR 0014: the worker never replays or records)
// and the classifier and the extractor on it. They share the one client and so the one limiter,
// which keeps the day's count in the usage file the dev tool's record runs also use: two
// limiters in one process would each allow the free tier's 15 requests a minute.
func newModelSteps(ctx context.Context, cfg platform.WorkerConfig, models llm.Config, store *claims.Store,
	objects *documents.Objects) (*pipeline.Classifier, *pipeline.Extractor, error) {
	if err := llm.RequireLive(cfg.LLMMode); err != nil {
		return nil, nil, err
	}
	provider, err := gemini.New(ctx, cfg.GeminiAPIKey, gemini.Options{})
	if err != nil {
		return nil, nil, err
	}
	limiter, err := llm.NewLimiter(models.Limits(), cfg.LLMUsageFile)
	if err != nil {
		return nil, nil, err
	}
	client, err := llm.NewClient(llm.Options{Mode: llm.ModeLive, Provider: provider, Limiter: limiter, Config: models})
	if err != nil {
		return nil, nil, err
	}
	return &pipeline.Classifier{Store: store, Objects: objects, Config: models, Model: client},
		&pipeline.Extractor{Store: store, Objects: objects, Config: models, Model: client}, nil
}
